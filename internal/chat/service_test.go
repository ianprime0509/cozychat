package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"ianjohnson.dev/cozychat/internal/config"
	"ianjohnson.dev/cozychat/internal/provider"
)

// newRecordingService returns a service whose fake LLM answers every request with
// reply, recording the messages each request carried into received.
func newRecordingService(t *testing.T, dbPath, personaDir, reply string, received *[]llmRequest) *Service {
	t.Helper()

	var mu sync.Mutex
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request llmRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode LLM request: %v", err)
			return
		}

		mu.Lock()
		*received = append(*received, request)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", reply)
		w.(http.Flusher).Flush()
	}))
	t.Cleanup(llm.Close)

	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)
	return svc
}

// llmRequest is the part of a request to the LLM that tests assert on.
type llmRequest struct {
	Messages []llmMessage `json:"messages"`
}

type llmMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// awaitTitle waits for a chat to have a title, so that a test can assert on the
// chat once the generation of that title has landed.
func awaitTitle(t *testing.T, svc *Service, chatID uuid.UUID) string {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if chat := svc.GetChat(chatID); chat != nil && chat.Metadata.Title != "" {
			return chat.Metadata.Title
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("no title was generated")
	return ""
}

// newTestService returns a service whose LLM streams a chunk every chunkDelay
// until the stream is cancelled, persisting chats to dbPath and reading
// personas from personaDir.
func newTestService(t *testing.T, dbPath, personaDir string, chunkDelay time.Duration) *Service {
	t.Helper()

	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter is not a http.Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for range 20 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" chunk\"}}]}\n\n")
			flusher.Flush()
			time.Sleep(chunkDelay)
		}
	}))
	t.Cleanup(llm.Close)

	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)
	return svc
}

// awaitGeneration waits for the generation for a node to finish, so that its
// last writes land before a test's temporary directories are removed. A node
// dropped when its generation ended, as an ephemeral node is, counts as
// finished.
func awaitGeneration(t *testing.T, svc *Service, chatID, nodeID uuid.UUID) *Node {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if node := svc.GetChat(chatID).Node(nodeID); node == nil || !node.Pending {
			return node
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("generation did not finish")
	return nil
}

// awaitChatError waits for a failed generation to report its error on the chat,
// so that a test can assert on what the UI is given.
func awaitChatError(t *testing.T, svc *Service, chatID uuid.UUID) string {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if chat := svc.GetChat(chatID); chat != nil && chat.Error != "" {
			return chat.Error
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("generation reported no error")
	return ""
}

// TestStoppedResponseKeepsStreamedContent covers stopping a streaming response:
// the message stays in the chat, finalized immediately with the content streamed
// so far, and the cancelled generation writes nothing more.
func TestStoppedResponseKeepsStreamedContent(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newTestService(t, dbPath, personaDir, 200*time.Millisecond)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	var streamed *Node
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if node := svc.GetChat(chat.ID).Node(responseID); node != nil && node.Content != "" {
			streamed = node
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if streamed == nil {
		t.Fatal("generation did not start streaming")
	}

	stopped, err := svc.StopGeneration(chat.ID, responseID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Pending {
		t.Errorf("stopped response still pending: %+v", stopped)
	}
	if stopped.Content == "" || !strings.HasPrefix(stopped.Content, streamed.Content) {
		t.Errorf("stopped content %q is not the content streamed so far %q", stopped.Content, streamed.Content)
	}

	time.Sleep(2 * time.Second)
	if got := svc.GetChat(chat.ID).Node(responseID); got == nil || got.Content != stopped.Content {
		t.Errorf("cancelled generation kept writing: %+v", got)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	got := reloaded.GetChat(chat.ID)
	if got == nil {
		t.Fatal("chat not found after reload")
	}
	if len(got.Nodes) != 3 {
		t.Errorf("nodes after reload: got %d, want 3", len(got.Nodes))
	}
	if node := got.Node(responseID); node == nil || node.Pending || node.Content != stopped.Content {
		t.Errorf("stopped response not persisted: %+v", node)
	}
}

// TestRespondToPendingMessageFails covers the API refusing to make a user message
// a child of an incomplete response.
func TestRespondToPendingMessageFails(t *testing.T) {
	svc := newTestService(t, filepath.Join(t.TempDir(), "chats.db"), t.TempDir(), 200*time.Millisecond)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	if _, _, err := svc.Respond(chat.ID, responseID, "and then", nil, &Model{ID: "test/model"}); err == nil {
		t.Error("responding to a pending message succeeded")
	}
	if got := svc.GetChat(chat.ID); len(got.Nodes) != 3 {
		t.Errorf("nodes after refused response: got %d, want 3", len(got.Nodes))
	}

	awaitGeneration(t, svc, chat.ID, responseID)
	awaitTitle(t, svc, chat.ID)
}

// rawLLMMessage is an LLM message whose content may be a string or a content
// array, as sent for user messages with images.
type rawLLMMessage struct {
	Role    string          `json:"role"`
	Content json.RawMessage `json:"content"`
}

// TestUserMessageImagesPersistedAndSent covers a user message with attached
// images: they are stored on the node, survive a reload, and are sent to the
// LLM as image parts following the message text.
func TestUserMessageImagesPersistedAndSent(t *testing.T) {
	var mu sync.Mutex
	var received [][]rawLLMMessage
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Messages []rawLLMMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode LLM request: %v", err)
			return
		}
		mu.Lock()
		received = append(received, request.Messages)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}))
	t.Cleanup(llm.Close)

	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	images := []string{"data:image/png;base64,aa==", "data:image/png;base64,bb=="}
	user, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", images, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(user.Images, images) {
		t.Errorf("returned user node images: got %q, want %q", user.Images, images)
	}

	awaitGeneration(t, svc, chat.ID, responseID)

	mu.Lock()
	messages := received[0]
	mu.Unlock()

	var userMessage *rawLLMMessage
	for i := range messages {
		if messages[i].Role == "user" {
			userMessage = &messages[i]
			break
		}
	}
	if userMessage == nil {
		t.Fatal("LLM request carried no user message")
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(userMessage.Content, &parts); err != nil {
		t.Fatalf("user message content is not a content array: %s", userMessage.Content)
	}
	want := []struct {
		Type string
		Text string
		URL  string
	}{
		{Type: "text", Text: "hi"},
		{Type: "image_url", URL: images[0]},
		{Type: "image_url", URL: images[1]},
	}
	if len(parts) != len(want) {
		t.Fatalf("user message parts: got %+v, want %d parts", parts, len(want))
	}
	for i, w := range want {
		if parts[i].Type != w.Type || parts[i].Text != w.Text || parts[i].ImageURL.URL != w.URL {
			t.Errorf("part %d: got %+v, want type %q text %q url %q", i, parts[i], w.Type, w.Text, w.URL)
		}
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	got := reloaded.GetChat(chat.ID)
	if got == nil {
		t.Fatal("chat not found after reload")
	}
	if node := got.Node(user.ID); node == nil || !reflect.DeepEqual(node.Images, images) {
		t.Errorf("images not persisted: %+v", node)
	}
}

// TestListModelsReportsImageSupport covers detecting image support from the
// models endpoint: either a vision capability or an image input modality marks
// image input, an image output modality marks image output, and models
// reporting none of those support neither.
func TestListModelsReportsImageSupport(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[
			{"id":"vision-model","capabilities":{"vision":true},"architecture":{"input_modalities":["text","image"]}},
			{"id":"modality-model","architecture":{"input_modalities":["text","image"]}},
			{"id":"image-output-model","architecture":{"input_modalities":["text"],"output_modalities":["image"]}},
			{"id":"plain-model","capabilities":{"function_calling":true},"architecture":{"input_modalities":["text"]}}
		]}`)
	}))
	t.Cleanup(llm.Close)

	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: llm.URL}}, filepath.Join(t.TempDir(), "chats.db"), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)

	models, err := svc.ListModels(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := []provider.ModelInfo{
		{ID: "vision-model", SupportsImages: true},
		{ID: "modality-model", SupportsImages: true},
		{ID: "image-output-model", SupportsImageOutput: true},
		{ID: "plain-model"},
	}
	if !reflect.DeepEqual(models, want) {
		t.Errorf("models: got %+v, want %+v", models, want)
	}
}

// wireMessage is a message as it appears in a request to the LLM, whose
// content may be a string or a content array and whose tool calls carry raw
// arguments.
type wireMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCallID string          `json:"tool_call_id"`
	ToolCalls  []struct {
		ID       string `json:"id"`
		Type     string `json:"type"`
		Function struct {
			Name      string `json:"name"`
			Arguments string `json:"arguments"`
		} `json:"function"`
	} `json:"tool_calls"`
}

// txt2imgRequest is a request to the stable-diffusion.cpp txt2img endpoint.
type txt2imgRequest struct {
	Model          string `json:"model"`
	Prompt         string `json:"prompt"`
	NegativePrompt string `json:"negative_prompt"`
	Width          int    `json:"width"`
	Height         int    `json:"height"`
}

// newToolService returns a service whose LLM answers the first chat completion
// of each generation with a create-image tool call and later ones with reply,
// and whose txt2img endpoint returns image, recording the LLM messages and
// txt2img requests it receives.
func newToolService(t *testing.T, dbPath, personaDir, reply string, requests *[][]wireMessage, images *[]txt2imgRequest) *Service {
	t.Helper()

	var mu sync.Mutex
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var request struct {
				Messages []wireMessage `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode LLM request: %v", err)
				return
			}
			sawToolResult := false
			for _, message := range request.Messages {
				if message.Role == "tool" {
					sawToolResult = true
				}
			}
			mu.Lock()
			*requests = append(*requests, request.Messages)
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			if !sawToolResult {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{\"prompt\":\"a cozy room\",\"aspect_ratio\":\"1:1\"}"}}]}}]}`+"\n\n")
				flusher.Flush()
				fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
				flusher.Flush()
				return
			}
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", reply)
			flusher.Flush()
		case "/sdapi/v1/txt2img":
			var request txt2imgRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode txt2img request: %v", err)
				return
			}
			mu.Lock()
			*images = append(*images, request)
			mu.Unlock()
			fmt.Fprint(w, `{"images":["aW1hZ2U="]}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"test/model","capabilities":{"vision":true}}]}`)
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
	}))
	t.Cleanup(llm.Close)

	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{
		URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image",
	}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)
	return svc
}

// TestCreateImageToolLoop covers a generation that carries out the
// create-image tool: the tool call is recorded on the assistant response, the
// image lands on a tool node, the tool result goes back to the LLM, and the
// response completing the generation follows the tool node. All of it
// persists, and the title is generated from the conversation as usual.
func TestCreateImageToolLoop(t *testing.T) {
	var mu sync.Mutex
	var requests [][]wireMessage
	var images []txt2imgRequest
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newToolService(t, dbPath, personaDir, "Here is your image.", &requests, &images)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	if chat.Metadata.ImageModel != "test/image" {
		t.Errorf("image model of a new chat: got %q, want the configured default", chat.Metadata.ImageModel)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "draw me a room", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	// Wait for the response completing the generation: the node after the
	// tool node, finalized.
	var final *Node
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got := svc.GetChat(chat.ID)
		if len(got.Nodes) >= 5 && got.Nodes[4].Type == TypeAssistant && !got.Nodes[4].Pending {
			final = got.Nodes[4]
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if final == nil {
		t.Fatal("the generation did not complete")
	}

	got := svc.GetChat(chat.ID)
	requested := got.Node(responseID)
	if requested == nil || requested.Type != TypeAssistant || requested.Pending {
		t.Fatalf("assistant response requesting the tool call: %+v", requested)
	}
	if requested.Content != "" {
		t.Errorf("assistant response content: got %q, want none", requested.Content)
	}
	if len(requested.ToolCalls) != 1 {
		t.Fatalf("recorded tool calls: got %+v, want 1", requested.ToolCalls)
	}
	call := requested.ToolCalls[0]
	if call.ID != "call_1" || call.Name != "create-image" {
		t.Errorf("recorded tool call: %+v", call)
	}
	var input map[string]string
	if err := json.Unmarshal(call.Input, &input); err != nil || input["prompt"] != "a cozy room" || input["aspect_ratio"] != "1:1" {
		t.Errorf("recorded tool call input: %s", call.Input)
	}

	tool := got.Children(requested.ID)[0]
	if tool == nil || tool.Type != TypeTool || tool.Pending {
		t.Fatalf("tool node: %+v", tool)
	}
	if tool.ToolCallID != "call_1" || tool.ToolName != "create-image" {
		t.Errorf("tool node identification: %+v", tool)
	}
	if modelID(tool.Model) != "test/image" {
		t.Errorf("tool node model: got %q, want %q", modelID(tool.Model), "test/image")
	}
	if tool.Content != "The image was generated successfully." {
		t.Errorf("tool node content: got %q", tool.Content)
	}
	if !reflect.DeepEqual(tool.Images, []string{"data:image/png;base64,aW1hZ2U="}) {
		t.Errorf("tool node images: got %+v", tool.Images)
	}

	if final.Parent == nil || *final.Parent != tool.ID {
		t.Errorf("final response parent: got %v, want the tool node %s", final.Parent, tool.ID)
	}
	if final.Content != "Here is your image." || modelID(final.Model) != "test/model" {
		t.Errorf("final response: content %q, model %q", final.Content, modelID(final.Model))
	}

	mu.Lock()
	if len(images) != 1 {
		t.Errorf("txt2img requests: got %d, want 1", len(images))
	} else if want := (txt2imgRequest{Model: "test/image", Prompt: "a cozy room", Width: 1024, Height: 1024}); images[0] != want {
		t.Errorf("txt2img request: got %+v, want %+v", images[0], want)
	}
	mu.Unlock()

	if len(requests) < 2 {
		t.Fatalf("LLM requests: got %d, want at least 2", len(requests))
	}
	var toolCallMessage, toolResultMessage *wireMessage
	for i := range requests[1] {
		message := &requests[1][i]
		if message.Role == "assistant" && len(message.ToolCalls) > 0 {
			toolCallMessage = message
		}
		if message.Role == "tool" {
			toolResultMessage = message
		}
	}
	if toolCallMessage == nil {
		t.Fatal("the second request carried no assistant tool calls")
	}
	if len(toolCallMessage.ToolCalls) != 1 {
		t.Fatalf("assistant tool calls: got %+v, want 1", toolCallMessage.ToolCalls)
	}
	sent := toolCallMessage.ToolCalls[0]
	if sent.ID != "call_1" || sent.Type != "function" || sent.Function.Name != "create-image" ||
		sent.Function.Arguments != `{"prompt":"a cozy room","aspect_ratio":"1:1"}` {
		t.Errorf("assistant tool call sent to the LLM: %+v", sent)
	}
	if toolResultMessage == nil {
		t.Fatal("the second request carried no tool result")
	}
	// The test model supports vision, so the tool result carries the image
	// alongside the text.
	if toolResultMessage.ToolCallID != "call_1" {
		t.Errorf("tool result sent to the LLM: %+v", toolResultMessage)
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if err := json.Unmarshal(toolResultMessage.Content, &parts); err != nil || len(parts) != 2 ||
		parts[0].Type != "text" || parts[0].Text != "The image was generated successfully." ||
		parts[1].Type != "image_url" || parts[1].ImageURL == nil || parts[1].ImageURL.URL != "data:image/png;base64,aW1hZ2U=" {
		t.Errorf("tool result sent to the LLM: %s", toolResultMessage.Content)
	}

	awaitTitle(t, svc, chat.ID)

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	persisted := reloaded.GetChat(chat.ID)
	if persisted == nil {
		t.Fatal("chat not found after reload")
	}
	if len(persisted.Nodes) != 5 {
		t.Errorf("nodes after reload: got %d, want 5", len(persisted.Nodes))
	}
	if node := persisted.Node(tool.ID); node == nil || node.Type != TypeTool || node.Content != "The image was generated successfully." ||
		!reflect.DeepEqual(node.Images, []string{"data:image/png;base64,aW1hZ2U="}) {
		t.Errorf("tool node after reload: %+v", node)
	}
	if node := persisted.Node(final.ID); node == nil || node.Content != "Here is your image." {
		t.Errorf("final response after reload: %+v", node)
	}
}

// TestReadSkillToolLoop covers a generation that carries out the read-skill
// tool: the system prompt lists the available skills, the tool node holds
// the skill file's contents, and the next completion sees them as the tool
// result. Invalid skills are not listed.
func TestReadSkillToolLoop(t *testing.T) {
	var mu sync.Mutex
	var requests [][]wireMessage
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected request path %q", r.URL.Path)
			return
		}
		var request struct {
			Messages []wireMessage `json:"messages"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode LLM request: %v", err)
			return
		}
		sawToolResult := false
		for _, message := range request.Messages {
			if message.Role == "tool" {
				sawToolResult = true
			}
		}
		mu.Lock()
		requests = append(requests, request.Messages)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		if !sawToolResult {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"read-skill","arguments":"{\"name\":\"greet\"}"}}]}}]}`+"\n\n")
			flusher.Flush()
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			flusher.Flush()
			return
		}
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Hi there."}}]}`+"\n\n")
		flusher.Flush()
	}))
	t.Cleanup(llm.Close)

	dbPath, personaDir, skillsDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	skillDir := filepath.Join(skillsDir, "greet")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillContent := "---\nname: greet\ndescription: Greeting people.\n---\n\nSay hello warmly.\n"
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(skillContent), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(skillsDir, "invalid"), 0o755); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{
		URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image",
	}}, dbPath, personaDir, skillsDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	var final *Node
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got := svc.GetChat(chat.ID)
		for _, node := range got.Nodes {
			if node.Type == TypeAssistant && !node.Pending && node.ID != responseID && node.Content == "Hi there." {
				final = node
			}
		}
		if final != nil {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if final == nil {
		t.Fatal("the generation did not complete")
	}

	got := svc.GetChat(chat.ID)
	requested := got.Node(responseID)
	if requested == nil || len(requested.ToolCalls) != 1 || requested.ToolCalls[0].Name != "read-skill" {
		t.Fatalf("recorded tool call: %+v", requested)
	}
	tool := got.Children(requested.ID)[0]
	if tool == nil || tool.Type != TypeTool || tool.Pending || tool.Content != skillContent {
		t.Errorf("tool node: %+v", tool)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(requests) < 2 {
		t.Fatalf("LLM requests: got %d, want at least 2", len(requests))
	}
	if !strings.Contains(string(requests[0][0].Content), "- greet - Greeting people.") {
		t.Errorf("first request system prompt: %s", requests[0][0].Content)
	}
	if strings.Contains(string(requests[0][0].Content), "invalid") {
		t.Errorf("first request system prompt lists an invalid skill: %s", requests[0][0].Content)
	}
	var toolResult *wireMessage
	for i := range requests[1] {
		if requests[1][i].Role == "tool" {
			toolResult = &requests[1][i]
		}
	}
	if toolResult == nil || !strings.Contains(string(toolResult.Content), "Say hello warmly.") {
		t.Errorf("tool result sent to the LLM: %+v", toolResult)
	}
}

// illustrationRequest is an LLM request the illustration tests assert on.
// ToolChoice is the raw tool_choice of the request: a named tool is sent as a
// JSON object naming it.
type illustrationRequest struct {
	Messages   []wireMessage   `json:"messages"`
	ToolChoice json.RawMessage `json:"tool_choice"`
}

// requiresCreateImage reports whether a recorded request required the
// create-image tool.
func (r illustrationRequest) requiresCreateImage() bool {
	return strings.Contains(string(r.ToolChoice), "create-image")
}

// newIllustrationService returns a service whose LLM answers completions that
// require a tool choice with a create-image tool call and the others with
// reply, and whose txt2img endpoint answers with image, optionally failing and
// optionally delaying. It records the LLM requests and txt2img requests it
// receives.
func newIllustrationService(t *testing.T, dbPath, personaDir, reply string, imageDelay time.Duration, failImages bool, requests *[]illustrationRequest, images *[]txt2imgRequest) *Service {
	t.Helper()

	var mu sync.Mutex
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var request illustrationRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode LLM request: %v", err)
				return
			}
			mu.Lock()
			*requests = append(*requests, request)
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			if len(request.ToolChoice) > 0 {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{\"prompt\":\"a knight in a watercolour room\",\"aspect_ratio\":\"1:1\"}"}}]}}]}`+"\n\n")
				flusher.Flush()
				fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
				flusher.Flush()
				return
			}
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":%q}}]}\n\n", reply)
			flusher.Flush()
		case "/sdapi/v1/txt2img":
			var request txt2imgRequest
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode txt2img request: %v", err)
				return
			}
			mu.Lock()
			*images = append(*images, request)
			mu.Unlock()
			if imageDelay > 0 {
				time.Sleep(imageDelay)
			}
			if failImages {
				w.WriteHeader(http.StatusInternalServerError)
				return
			}
			fmt.Fprint(w, `{"images":["aW1hZ2U="]}`)
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
	}))
	t.Cleanup(llm.Close)

	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{
		URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image",
	}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)
	return svc
}

// awaitAnnotation waits for a chat to have exactly one image annotation with
// the given pending state, returning it, so that a test can assert on it once
// the illustration generation has reached that point.
func awaitAnnotation(t *testing.T, svc *Service, chatID uuid.UUID, pending bool) *Annotation {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if chat := svc.GetChat(chatID); chat != nil && len(chat.Annotations) == 1 && chat.Annotations[0].Pending == pending {
			return chat.Annotations[0]
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("no image annotation in the %s state", map[bool]string{true: "pending", false: "completed"}[pending])
	return nil
}

// TestIllustrate covers the illustrate command: it attaches a pending image
// annotation to the last displayed message, the illustration generation
// requires the create-image tool, the generated image completes the
// annotation, and the annotation persists with the chat. Queuing a second
// illustration while the first is still generating attaches a second pending
// annotation to the same message.
func TestIllustrate(t *testing.T) {
	var mu sync.Mutex
	var requests []illustrationRequest
	var images []txt2imgRequest
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newIllustrationService(t, dbPath, personaDir, "A quiet room.", 300*time.Millisecond, false, &requests, &images)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hello", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	if title := awaitTitle(t, svc, chat.ID); title != "A quiet room." {
		t.Fatalf("title: got %q, want the reply", title)
	}

	first, err := svc.Illustrate(chat.ID, "the room, in watercolour")
	if err != nil {
		t.Fatal(err)
	}
	if first.Type != TypeAssistant || !first.Pending {
		t.Fatalf("illustration response: %+v", first)
	}
	// Queue a second illustration before the first has produced its image.
	second, err := svc.Illustrate(chat.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.Type != TypeAssistant || !second.Pending {
		t.Fatalf("second illustration response: %+v", second)
	}

	got := svc.GetChat(chat.ID)
	if len(got.Annotations) != 2 {
		t.Fatalf("annotations after queuing two illustrations: %+v", got.Annotations)
	}
	for _, annotation := range got.Annotations {
		if annotation.Type != AnnotationTypeImage || annotation.NodeID != responseID || !annotation.Pending || annotation.Content != "" {
			t.Errorf("pending annotation: %+v", annotation)
		}
	}
	// The displayed path still ends at the message the annotations are
	// attached to: the illustration branches are hidden system branches.
	if path := got.displayPath(); len(path) == 0 || path[len(path)-1].ID != responseID {
		t.Errorf("displayed path after illustrating: %v", ids(path))
	}

	// Both illustrations complete with the generated image.
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		got = svc.GetChat(chat.ID)
		if len(got.Annotations) == 2 && !got.Annotations[0].Pending && !got.Annotations[1].Pending {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(got.Annotations) != 2 || got.Annotations[0].Pending || got.Annotations[1].Pending {
		t.Fatalf("annotations after both illustrations: %+v", got.Annotations)
	}
	for _, annotation := range got.Annotations {
		if annotation.NodeID != responseID || annotation.Content != "data:image/png;base64,aW1hZ2U=" {
			t.Errorf("completed annotation: %+v", annotation)
		}
	}
	if got.Annotations[0].ID == got.Annotations[1].ID {
		t.Error("both illustrations produced the same annotation")
	}

	// The title generated from the conversation is untouched by the
	// illustrations, which answer a system message of their own.
	if title := svc.GetChat(chat.ID).Metadata.Title; title != "A quiet room." {
		t.Errorf("title after illustrating: got %q", title)
	}

	// The illustration exchanges are ephemeral: once their generations ended,
	// their system messages, responses, and tool nodes are out of the chat.
	if !awaitCondition(func() bool {
		for _, n := range svc.GetChat(chat.ID).Nodes {
			if n.Ephemeral {
				return false
			}
		}
		return true
	}) {
		t.Error("the illustration exchanges were kept in the chat")
	}

	mu.Lock()
	if len(images) != 2 {
		t.Errorf("txt2img requests: got %d, want 2", len(images))
	} else if want := (txt2imgRequest{Model: "test/image", Prompt: "a knight in a watercolour room", Width: 1024, Height: 1024}); images[0] != want || images[1] != want {
		t.Errorf("txt2img requests: got %+v and %+v, want %+v twice", images[0], images[1], want)
	}
	// The first illustration asked for the guidance; the second's did not.
	// Both completions required the tool, and their last message was the
	// system message asking for the illustration.
	var toolChoices, withGuidance int
	for _, request := range requests {
		if request.requiresCreateImage() {
			toolChoices++
			last := request.Messages[len(request.Messages)-1]
			var content string
			if last.Role != "user" || json.Unmarshal(last.Content, &content) != nil || !strings.HasPrefix(content, "SYSTEM: Illustrate") {
				t.Errorf("last message of an illustration completion: %+v", last)
			}
			if strings.Contains(content, "focusing on the room, in watercolour") {
				withGuidance++
			}
		}
	}
	mu.Unlock()
	if toolChoices != 2 || withGuidance != 1 {
		t.Errorf("illustration completions: got %d requiring the tool and %d carrying the guidance, want 2 and 1", toolChoices, withGuidance)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	persisted := reloaded.GetChat(chat.ID)
	if persisted == nil {
		t.Fatal("chat not found after reload")
	}
	if len(persisted.Annotations) != 2 {
		t.Fatalf("annotations after reload: %+v", persisted.Annotations)
	}
	for _, annotation := range persisted.Annotations {
		if annotation.Pending || annotation.Type != AnnotationTypeImage || annotation.NodeID != responseID || annotation.Content != "data:image/png;base64,aW1hZ2U=" {
			t.Errorf("annotation after reload: %+v", annotation)
		}
	}
}

// TestIllustrateNode covers illustrating up to an earlier message: the
// ephemeral branch starts at that message, the annotation is attached to it,
// and the generation's context stops there instead of including later turns.
func TestIllustrateNode(t *testing.T) {
	var requests []illustrationRequest
	var images []txt2imgRequest
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newIllustrationService(t, dbPath, personaDir, "A quiet room.", 300*time.Millisecond, false, &requests, &images)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, firstResponseID, err := svc.Respond(chat.ID, chat.Root().ID, "hello", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, firstResponseID)
	awaitTitle(t, svc, chat.ID)

	_, secondResponseID, err := svc.Respond(chat.ID, firstResponseID, "a second message", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, secondResponseID)

	if _, err := svc.IllustrateNode(chat.ID, uuid.New(), ""); err == nil {
		t.Error("illustrating a missing message succeeded")
	}
	if _, err := svc.IllustrateNode(chat.ID, chat.Root().ID, ""); err == nil {
		t.Error("illustrating from the root message succeeded")
	}

	if _, err := svc.IllustrateNode(chat.ID, firstResponseID, ""); err != nil {
		t.Fatal(err)
	}
	pending := awaitAnnotation(t, svc, chat.ID, true)
	if pending.NodeID != firstResponseID {
		t.Errorf("annotation attached to %s, want the first response %s", pending.NodeID, firstResponseID)
	}

	// The illustration completes, and its request carried only the first turn.
	awaitAnnotation(t, svc, chat.ID, false)
	for _, request := range requests {
		if !request.requiresCreateImage() {
			continue
		}
		for _, message := range request.Messages {
			if strings.Contains(string(message.Content), "second") {
				t.Errorf("illustration request included later turns: %s", message.Content)
			}
		}
	}
}

// TestIllustrateFailureDropsPendingAnnotation covers an illustration whose
// image generation fails: the error is reported on the chat, and the pending
// annotation is dropped instead of being left pending forever.
func TestIllustrateFailureDropsPendingAnnotation(t *testing.T) {
	var requests []illustrationRequest
	var images []txt2imgRequest
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newIllustrationService(t, dbPath, personaDir, "A quiet room.", 300*time.Millisecond, true, &requests, &images)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hello", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	awaitTitle(t, svc, chat.ID)

	if _, err := svc.Illustrate(chat.ID, ""); err != nil {
		t.Fatal(err)
	}
	awaitAnnotation(t, svc, chat.ID, true)

	if chatError := awaitChatError(t, svc, chat.ID); !strings.Contains(chatError, "generate image") {
		t.Errorf("chat error after a failed illustration: %q", chatError)
	}
	if !awaitCondition(func() bool { return len(svc.GetChat(chat.ID).Annotations) == 0 }) {
		t.Error("the pending annotation was not dropped after the failed illustration")
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if persisted := reloaded.GetChat(chat.ID); persisted == nil || len(persisted.Annotations) != 0 {
		t.Errorf("annotations after reload: %+v", persisted)
	}
}

// TestDeleteAnnotation covers deleting annotations: a pending annotation is
// dropped for good even while its generation runs, a completed illustration is
// removed from the chat and does not persist with it, and deleting an
// annotation that is not there fails.
func TestDeleteAnnotation(t *testing.T) {
	var requests []illustrationRequest
	var images []txt2imgRequest
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newIllustrationService(t, dbPath, personaDir, "A quiet room.", 300*time.Millisecond, false, &requests, &images)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hello", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	awaitTitle(t, svc, chat.ID)

	// A pending annotation is dropped for good: the generation behind it
	// completes into the annotation it no longer belongs to.
	if _, err := svc.Illustrate(chat.ID, ""); err != nil {
		t.Fatal(err)
	}
	pending := awaitAnnotation(t, svc, chat.ID, true)
	if _, err := svc.DeleteAnnotation(chat.ID, pending.ID); err != nil {
		t.Fatal(err)
	}
	if !awaitCondition(func() bool { return len(svc.GetChat(chat.ID).Annotations) == 0 }) {
		t.Error("the pending annotation was not deleted")
	}
	if !awaitCondition(func() bool {
		for _, n := range svc.GetChat(chat.ID).Nodes {
			if n.Ephemeral {
				return false
			}
		}
		return true
	}) {
		t.Fatal("the illustration generation did not finish")
	}
	if annotations := svc.GetChat(chat.ID).Annotations; len(annotations) != 0 {
		t.Errorf("annotations after the dropped illustration completed: %+v", annotations)
	}

	// A completed illustration is removed from the chat and does not persist.
	if _, err := svc.Illustrate(chat.ID, ""); err != nil {
		t.Fatal(err)
	}
	done := awaitAnnotation(t, svc, chat.ID, false)
	if _, err := svc.DeleteAnnotation(chat.ID, uuid.New()); err == nil {
		t.Error("deleting an annotation that is not there succeeded")
	}
	updated, err := svc.DeleteAnnotation(chat.ID, done.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(updated.Annotations) != 0 {
		t.Errorf("annotations after deleting the illustration: %+v", updated.Annotations)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if persisted := reloaded.GetChat(chat.ID); persisted == nil || len(persisted.Annotations) != 0 {
		t.Errorf("annotations after reload: %+v", persisted)
	}
}

// TestGenerateTitleAfterIllustration covers the title command after an
// illustration: the illustration's system branch is hidden, so the title is
// requested on top of the message the illustration is attached to, the
// annotation survives the title exchange, and the title exchange is ephemeral
// like the illustration's was.
func TestGenerateTitleAfterIllustration(t *testing.T) {
	var requests []illustrationRequest
	var images []txt2imgRequest
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newIllustrationService(t, dbPath, personaDir, "A Quiet Room.", 300*time.Millisecond, false, &requests, &images)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hello", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	awaitTitle(t, svc, chat.ID)

	if _, err := svc.Illustrate(chat.ID, ""); err != nil {
		t.Fatal(err)
	}
	awaitAnnotation(t, svc, chat.ID, false)

	// A hand-set title tells the regenerated title apart from the automatic one.
	if _, err := svc.SetTitle(chat.ID, "Stale Title"); err != nil {
		t.Fatal(err)
	}

	title, err := svc.GenerateTitle(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if title.Type != TypeAssistant || !title.Pending {
		t.Fatalf("title response: %+v", title)
	}

	// The title reply becomes the chat's title, and the title exchange is out
	// of the chat once the generation ended.
	if !awaitCondition(func() bool {
		got := svc.GetChat(chat.ID)
		return got.Metadata.Title == "A Quiet Room." && got.Node(title.ID) == nil
	}) {
		t.Errorf("title after generating one: %q, and the title response kept: %v",
			svc.GetChat(chat.ID).Metadata.Title, svc.GetChat(chat.ID).Node(title.ID))
	}

	annotations := svc.GetChat(chat.ID).Annotations
	if len(annotations) != 1 || annotations[0].NodeID != responseID || annotations[0].Content != "data:image/png;base64,aW1hZ2U=" {
		t.Errorf("annotations after titling: %+v", annotations)
	}
}

// awaitCondition reports whether condition became true within 10 seconds.
func awaitCondition(condition func() bool) bool {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// TestStoppedToolGeneration covers stopping a generation while its image tool
// is running: the tool node is finalized with nothing generated, and the
// generation ends without starting another completion.
func TestStoppedToolGeneration(t *testing.T) {
	var mu sync.Mutex
	var requests [][]wireMessage
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var request struct {
				Messages []wireMessage `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode LLM request: %v", err)
				return
			}
			mu.Lock()
			requests = append(requests, request.Messages)
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{\"prompt\":\"a cozy room\",\"aspect_ratio\":\"1:1\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		case "/sdapi/v1/txt2img":
			// Block until the generation is stopped, standing in for an
			// image still generating.
			select {
			case <-r.Context().Done():
			case <-time.After(10 * time.Second):
			}
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
	}))
	t.Cleanup(llm.Close)

	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image"}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "draw me a room", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	var toolID uuid.UUID
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		for _, node := range svc.GetChat(chat.ID).Nodes {
			if node.Type == TypeTool && node.Pending {
				toolID = node.ID
				break
			}
		}
		if toolID != uuid.Nil() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if toolID == uuid.Nil() {
		t.Fatal("the tool node never appeared")
	}

	stopped, err := svc.StopGeneration(chat.ID, toolID)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Pending || stopped.Content != "" || stopped.Images != nil {
		t.Errorf("stopped tool node: %+v", stopped)
	}

	time.Sleep(time.Second)
	got := svc.GetChat(chat.ID)
	if len(got.Nodes) != 4 {
		t.Errorf("nodes after the stop: got %d, want 4", len(got.Nodes))
	}
	if requested := got.Node(responseID); requested == nil || len(requested.ToolCalls) != 1 {
		t.Errorf("assistant response after the stop: %+v", requested)
	}
	mu.Lock()
	n := len(requests)
	mu.Unlock()
	if n != 1 {
		t.Errorf("LLM requests after the stop: got %d, want 1", n)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(chat.ID); got == nil || len(got.Nodes) != 4 {
		t.Errorf("nodes after reload: %+v", got)
	}
}

// TestToolStepsAreLimited covers a generation whose LLM keeps asking for images
// beyond the tool step limit: the limit is reached after maxToolSteps image
// generations, and the tool calls of the completion that follows them are
// recorded on its response but not carried out.
func TestToolStepsAreLimited(t *testing.T) {
	var mu sync.Mutex
	var completions, generations int
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var request struct {
				Messages []wireMessage `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode LLM request: %v", err)
				return
			}
			// The title request is answered plainly: the generation it
			// belongs to has no tool calls left to make.
			title := strings.Contains(string(request.Messages[len(request.Messages)-1].Content), "brief title")

			mu.Lock()
			id := fmt.Sprintf("call_%d", completions)
			completions++
			mu.Unlock()

			w.Header().Set("Content-Type", "text/event-stream")
			if title {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Many Rooms"}}]}`+"\n\n")
				return
			}
			fmt.Fprintf(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":%q,"type":"function","function":{"name":"create-image","arguments":"{\"prompt\":\"a cozy room\",\"aspect_ratio\":\"1:1\"}"}}]}}]}`+"\n\n", id)
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
		case "/sdapi/v1/txt2img":
			mu.Lock()
			generations++
			mu.Unlock()
			fmt.Fprint(w, `{"images":["aW1hZ2U="]}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"test/model","capabilities":{"vision":true}}]}`)
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
	}))
	t.Cleanup(llm.Close)

	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{
		URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image",
	}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.Respond(chat.ID, chat.Root().ID, "draw me a room", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	if got := awaitTitle(t, svc, chat.ID); got != "Many Rooms" {
		t.Errorf("title: got %q, want %q", got, "Many Rooms")
	}
	got := svc.GetChat(chat.ID)

	// The response whose tool calls were recorded but not carried out is the
	// one carrying the call the completion at the limit requested.
	var last *Node
	for _, node := range got.Nodes {
		if node.Type == TypeAssistant && len(node.ToolCalls) == 1 && node.ToolCalls[0].ID == fmt.Sprintf("call_%d", maxToolSteps) {
			last = node
		}
	}
	if last == nil {
		t.Fatal("no response recorded the tool calls of the completion at the limit")
	}

	mu.Lock()
	nc, ng := completions, generations
	mu.Unlock()
	if ng != maxToolSteps {
		t.Errorf("image generations: got %d, want %d", ng, maxToolSteps)
	}
	// The completions are the tool steps plus the completion at the limit
	// plus the title generation.
	if nc != maxToolSteps+2 {
		t.Errorf("completions: got %d, want %d", nc, maxToolSteps+2)
	}

	tools := 0
	for _, node := range got.Nodes {
		if node.Type == TypeTool {
			tools++
		}
	}
	if tools != maxToolSteps {
		t.Errorf("tool nodes: got %d, want %d", tools, maxToolSteps)
	}
	if last.Content != "" || last.Pending {
		t.Errorf("response at the limit: %+v", last)
	}
}

// TestRegenerateUserMessageAppendsResponse covers resending a user message that
// has no response yet: the new response is appended as a child of the message
// itself, rather than duplicating the message on a new branch.
func TestRegenerateUserMessageAppendsResponse(t *testing.T) {
	svc := newTestService(t, filepath.Join(t.TempDir(), "chats.db"), t.TempDir(), 200*time.Millisecond)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	user, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	if _, err := svc.DeleteNode(chat.ID, responseID); err != nil {
		t.Fatal(err)
	}

	response, err := svc.Regenerate(chat.ID, user.ID, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	if response.Parent == nil || *response.Parent != user.ID {
		t.Errorf("response parent: got %v, want the user message %s", response.Parent, user.ID)
	}

	got := svc.GetChat(chat.ID)
	if n := len(got.Children(user.ID)); n != 1 {
		t.Errorf("children of the user message: got %d, want 1", n)
	}
	if len(got.Nodes) != 3 {
		t.Errorf("nodes: got %d, want 3", len(got.Nodes))
	}
	path := got.VisiblePath()
	if len(path) != 3 || path[2].ID != response.ID {
		t.Errorf("visible path: %+v", path)
	}

	awaitGeneration(t, svc, chat.ID, response.ID)
	awaitTitle(t, svc, chat.ID)
}

// TestStreamedResponseIsReported covers what the UI needs to display a response
// as it streams in: the in-flight response is part of the chat the API returns.
func TestStreamedResponseIsReported(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter is not a http.Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, chunk := range []string{"Hello", " there"} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":{\"content\":\"%s\"}}]}\n\n", chunk)
			flusher.Flush()
			time.Sleep(200 * time.Millisecond)
		}
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(context.Background(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	got := unmarshalNodes(t, mustMarshal(t, svc.GetChat(chat.ID)))
	if len(got) != 3 {
		t.Fatalf("in-flight response missing from chat JSON: %d nodes", len(got))
	}
	if !got[2].Pending || got[2].ID != responseID.String() {
		t.Errorf("in-flight response misreported: %+v", got[2])
	}

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if node := svc.GetChat(chat.ID).Node(responseID); node != nil && !node.Pending {
			if node.Content != "Hello there" {
				t.Errorf("streamed content: got %q, want %q", node.Content, "Hello there")
			}
			awaitTitle(t, svc, chat.ID)
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatal("generation did not complete")
}

// TestStreamedThinkingIsStoredSeparately covers a model that reports reasoning:
// the thinking streams in as it arrives and is kept, and saved, separate from the
// answer.
func TestStreamedThinkingIsStoredSeparately(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter is not a http.Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, delta := range []string{
			`{"reasoning_content":"Thinking"}`,
			`{"reasoning_content":" hard"}`,
			`{"content":"Hello"}`,
			`{"content":" there"}`,
		} {
			fmt.Fprintf(w, "data: {\"choices\":[{\"delta\":%s}]}\n\n", delta)
			flusher.Flush()
			time.Sleep(200 * time.Millisecond)
		}
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "chats.db")
	svc, err := NewService(context.Background(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, dbPath, personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	sawThinkingAlone := false
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		node := svc.GetChat(chat.ID).Node(responseID)
		if node != nil && node.Thinking != "" {
			if node.Content != "" {
				t.Errorf("thinking landed in the answer: %+v", node)
			}
			sawThinkingAlone = true
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !sawThinkingAlone {
		t.Fatal("thinking did not stream in before the answer")
	}

	completed := awaitGeneration(t, svc, chat.ID, responseID)
	if completed.Thinking != "Thinking hard" || completed.Content != "Hello there" {
		t.Errorf("completed response: thinking %q, content %q", completed.Thinking, completed.Content)
	}
	awaitTitle(t, svc, chat.ID)

	reloaded := newTestService(t, dbPath, personas, time.Second)
	got := unmarshalNodes(t, mustMarshal(t, reloaded.GetChat(chat.ID)))
	if len(got) != 3 {
		t.Fatalf("nodes after reload: got %d, want 3", len(got))
	}
	if got[2].Thinking != "Thinking hard" || got[2].Content != "Hello there" {
		t.Errorf("persisted response: %+v", got[2])
	}
}

// TestSetTitlePersists covers renaming a chat through the service: the returned
// chat reports the new title, and so does one reloaded from disk.
func TestSetTitlePersists(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newTestService(t, dbPath, personaDir, time.Second)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}

	updated, err := svc.SetTitle(chat.ID, "A Room of One's Own")
	if err != nil {
		t.Fatal(err)
	}
	if updated.Metadata.Title != "A Room of One's Own" {
		t.Errorf("title: got %q", updated.Metadata.Title)
	}

	if _, err := svc.SetTitle(uuid.New(), "whatever"); err == nil {
		t.Error("setting the title of an unknown chat succeeded")
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(chat.ID); got == nil || got.Metadata.Title != "A Room of One's Own" {
		t.Errorf("title not persisted: %+v", got)
	}
}

// TestModelSelectionAndRecording covers the model a chat's generations run
// with: a new chat starts with the config's default model selected, a model
// given to Respond or Regenerate is recorded on the response node and in the
// chat's metadata, and every request to the LLM carries the model selected for
// it. A generation given no model uses the chat's current selection, which
// SetModel records and persists.
func TestModelSelectionAndRecording(t *testing.T) {
	var mu sync.Mutex
	var models []string
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Model string `json:"model"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode LLM request: %v", err)
			return
		}

		mu.Lock()
		models = append(models, request.Model)
		mu.Unlock()

		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "chats.db")
	svc, err := NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/default", PreserveReasoning: true}}}, dbPath, personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	if modelID(chat.Metadata.Model) != "test/default" {
		t.Errorf("model of a new chat: got %q, want the configured default", modelID(chat.Metadata.Model))
	}

	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "chosen/model"})
	if err != nil {
		t.Fatal(err)
	}
	if got := svc.GetChat(chat.ID).Metadata.Model; modelID(got) != "chosen/model" {
		t.Errorf("chat's selected model after responding: got %q, want %q", modelID(got), "chosen/model")
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	if got := svc.GetChat(chat.ID).Node(responseID); modelID(got.Model) != "chosen/model" {
		t.Errorf("response's model: got %q, want %q", modelID(got.Model), "chosen/model")
	}

	regenerated, err := svc.Regenerate(chat.ID, responseID, &Model{ID: "other/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, regenerated.ID)
	if got := svc.GetChat(chat.ID).Node(regenerated.ID); modelID(got.Model) != "other/model" {
		t.Errorf("regenerated response's model: got %q, want %q", modelID(got.Model), "other/model")
	}

	// The title generation that followed the first response ran with the model
	// selected for the chat at that point.
	mu.Lock()
	want := []string{"chosen/model", "chosen/model", "other/model"}
	if !reflect.DeepEqual(models, want) {
		t.Errorf("models of the LLM requests: got %+v, want %+v", models, want)
	}
	mu.Unlock()

	if _, err := svc.SetModel(chat.ID, &Model{ID: "persisted/model"}); err != nil {
		t.Fatal(err)
	}
	_, responseID, err = svc.Respond(chat.ID, regenerated.ID, "and then", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	if got := svc.GetChat(chat.ID).Node(responseID); modelID(got.Model) != "persisted/model" {
		t.Errorf("response's model with none given: got %q, want the chat's selection", modelID(got.Model))
	}

	reloaded := newTestService(t, dbPath, personas, time.Second)
	if got := reloaded.GetChat(chat.ID); got == nil || modelID(got.Metadata.Model) != "persisted/model" {
		t.Errorf("selected model after reload: %+v", got)
	}
}

// TestPreserveReasoning covers sending earlier reasoning back on a later
// turn: when the chat preserves reasoning, the next request carries the
// first response's reasoning_content; when it does not, it does not.
func TestPreserveReasoning(t *testing.T) {
	for _, preserve := range []bool{true, false} {
		t.Run(fmt.Sprintf("preserve=%v", preserve), func(t *testing.T) {
			var mu sync.Mutex
			var requests []struct {
				Messages []struct {
					Role             string  `json:"role"`
					ReasoningContent *string `json:"reasoning_content"`
				} `json:"messages"`
			}
			var count int
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var request struct {
					Messages []struct {
						Role             string  `json:"role"`
						ReasoningContent *string `json:"reasoning_content"`
					} `json:"messages"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Errorf("decode LLM request: %v", err)
					return
				}
				mu.Lock()
				requests = append(requests, request)
				count++
				first := count == 1
				mu.Unlock()
				w.Header().Set("Content-Type", "text/event-stream")
				if first {
					fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning_content\":\"secret thinking\"}}]}\n\n")
				}
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hi\"}}]}\n\n")
				w.(http.Flusher).Flush()
			}))
			defer llm.Close()

			personas := t.TempDir()
			if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
				t.Fatal(err)
			}
			svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{
				URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: preserve},
			}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Shutdown()

			chat, err := svc.CreateChat("test")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.SetTitle(chat.ID, "Test"); err != nil {
				t.Fatal(err)
			}
			_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model", PreserveReasoning: preserve})
			if err != nil {
				t.Fatal(err)
			}
			awaitGeneration(t, svc, chat.ID, responseID)
			_, secondID, err := svc.Respond(chat.ID, responseID, "and then", nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			awaitGeneration(t, svc, chat.ID, secondID)

			mu.Lock()
			defer mu.Unlock()
			if len(requests) < 2 {
				t.Fatalf("LLM requests: got %d, want at least 2", len(requests))
			}
			found := false
			for _, msg := range requests[1].Messages {
				if msg.Role == "assistant" && msg.ReasoningContent != nil && *msg.ReasoningContent == "secret thinking" {
					found = true
				}
			}
			if found != preserve {
				t.Errorf("second request preserved reasoning: got %v, want %v", found, preserve)
			}
		})
	}
}

// TestTitleGeneratedAfterFirstResponse covers the title a chat gets by itself: the
// first assistant response of a chat with no title is followed by a system message
// asking for a title, and its reply becomes the chat's title. The exchange is
// ephemeral, sent to the LLM but kept in no tree: the requests show what the LLM
// was actually sent, and the chat keeps nothing of it.
func TestTitleGeneratedAfterFirstResponse(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	var received []llmRequest
	svc := newRecordingService(t, dbPath, personaDir, "A Quiet Room", &received)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	if chat.Metadata.Title != "" {
		t.Errorf("title of a new chat: got %q, want none", chat.Metadata.Title)
	}

	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	if got := awaitTitle(t, svc, chat.ID); got != "A Quiet Room" {
		t.Errorf("title: got %q, want %q", got, "A Quiet Room")
	}

	prompt := llmMessage{Role: "system", Content: systemPrompt("You are a test persona.", nil)}
	want := []llmRequest{
		{Messages: []llmMessage{
			prompt,
			{Role: "user", Content: "hi"},
		}},
		{Messages: []llmMessage{
			prompt,
			{Role: "user", Content: "hi"},
			{Role: "assistant", Content: "A Quiet Room"},
			{Role: "user", Content: titleInstruction},
		}},
	}
	if !reflect.DeepEqual(received, want) {
		t.Errorf("requests to the LLM:\ngot %+v\nwant %+v", received, want)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	got := unmarshalNodes(t, mustMarshal(t, reloaded.GetChat(chat.ID)))
	if len(got) != 3 {
		t.Fatalf("nodes after reload: got %d, want 3", len(got))
	}
	for _, node := range got {
		if node.Type == "system" {
			t.Errorf("system message kept in the chat: %+v", node)
		}
	}
}

// TestTitleGenerationWithToolCall covers a title request the LLM answers with a
// tool call: the follow-up response completes the conversation, which asks for
// a title again, and the whole ephemeral chain — the first title request's tool
// step included — is out of the chat once the last generation ends.
func TestTitleGenerationWithToolCall(t *testing.T) {
	var mu sync.Mutex
	var titleRequests int
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/chat/completions":
			var request struct {
				Messages []wireMessage `json:"messages"`
			}
			if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
				t.Errorf("decode LLM request: %v", err)
				return
			}
			last := string(request.Messages[len(request.Messages)-1].Content)

			w.Header().Set("Content-Type", "text/event-stream")
			flusher := w.(http.Flusher)
			if !strings.Contains(last, "brief title") {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Hello"}}]}`+"\n\n")
				flusher.Flush()
				return
			}
			mu.Lock()
			titleRequests++
			first := titleRequests == 1
			mu.Unlock()
			if !first {
				fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"A Quiet Room"}}]}`+"\n\n")
				flusher.Flush()
				return
			}
			// The first title request asks for an image instead.
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{\"prompt\":\"a cozy room\",\"aspect_ratio\":\"1:1\"}"}}]}}]}`+"\n\n")
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			flusher.Flush()
		case "/sdapi/v1/txt2img":
			fmt.Fprint(w, `{"images":["aW1hZ2U="]}`)
		case "/v1/models":
			fmt.Fprint(w, `{"data":[{"id":"test/model","capabilities":{"vision":true}}]}`)
		default:
			t.Errorf("unexpected request path %q", r.URL.Path)
		}
	}))
	t.Cleanup(llm.Close)

	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(t.Context(), &config.Config{Provider: config.Provider{
		URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image",
	}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Shutdown)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)

	if got := awaitTitle(t, svc, chat.ID); got != "A Quiet Room" {
		t.Errorf("title: got %q, want %q", got, "A Quiet Room")
	}

	// The chat keeps the conversation and nothing of the two title exchanges,
	// in memory and after a reload.
	if !awaitCondition(func() bool {
		got := svc.GetChat(chat.ID)
		if len(got.Nodes) != 3 {
			return false
		}
		for _, n := range got.Nodes {
			if n.Ephemeral || n.Type == TypeSystem {
				return false
			}
		}
		return true
	}) {
		t.Errorf("chat after the title generations: %+v", svc.GetChat(chat.ID).Nodes)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(chat.ID); got == nil || len(got.Nodes) != 3 {
		t.Errorf("chat after reload: %+v", got)
	}
}

// TestAutoTitleSkippedWhenTitleSet covers a chat whose title was set explicitly:
// no title is requested for it, and its title is left alone.
func TestAutoTitleSkippedWhenTitleSet(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	var received []llmRequest
	svc := newRecordingService(t, dbPath, personaDir, "Not This Title", &received)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SetTitle(chat.ID, "An Explicit Title"); err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)

	if got := svc.GetChat(chat.ID); len(received) != 1 || got.Metadata.Title != "An Explicit Title" || len(got.Nodes) != 3 {
		t.Errorf("chat after a response with a title set: %d requests, %+v", len(received), got)
	}
}

// TestGenerateTitleOnDemand covers having the LLM title a chat on request: the
// title it gives replaces one already set, and it needs a completed assistant
// message at the end of the displayed path to ask from.
func TestGenerateTitleOnDemand(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	var received []llmRequest
	svc := newRecordingService(t, dbPath, personaDir, "A New Title", &received)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GenerateTitle(chat.ID); err == nil {
		t.Error("generating a title for a chat with no messages succeeded")
	}
	if _, err := svc.SetTitle(chat.ID, "An Explicit Title"); err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := svc.GenerateTitle(chat.ID); err == nil {
		t.Error("generating a title while a response is streaming succeeded")
	}
	awaitGeneration(t, svc, chat.ID, responseID)

	pending, err := svc.GenerateTitle(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, pending.ID)
	if got := svc.GetChat(chat.ID).Metadata.Title; got != "A New Title" {
		t.Errorf("title after generating one: got %q", got)
	}

	// The user message is appended on top of the last displayed message, the
	// title branch being hidden under a system message of its own.
	if svc.AppendNode(chat.ID, responseID, TypeUser, "and then", nil) == nil {
		t.Fatal("append node returned nothing")
	}
	if _, err := svc.GenerateTitle(chat.ID); err == nil {
		t.Error("generating a title from a branch ending in a user message succeeded")
	}

	if got := len(received); got != 2 {
		t.Errorf("requests to the LLM: got %d, want 2", got)
	}
}

// TestFailedGenerationDropsEmptyResponse covers a generation that fails before
// producing any content: the response is dropped from the chat rather than kept as
// an empty message, and the error is reported through the chat, in memory only.
func TestFailedGenerationDropsEmptyResponse(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"error":{"message":"The model 'test/model' does not exist"}}`))
	}))
	defer llm.Close()

	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(context.Background(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	failed := awaitChatError(t, svc, chat.ID)
	if !strings.Contains(failed, "does not exist") {
		t.Errorf("reported error: %q", failed)
	}
	got := svc.GetChat(chat.ID)
	if got.Node(responseID) != nil {
		t.Errorf("empty response kept in the chat: %+v", got.Node(responseID))
	}
	if len(got.Nodes) != 2 {
		t.Errorf("nodes: got %d, want 2", len(got.Nodes))
	}

	var api struct {
		Error string `json:"error"`
	}
	if err := json.Unmarshal(mustMarshal(t, got), &api); err != nil {
		t.Fatal(err)
	}
	if api.Error != failed {
		t.Errorf("error in chat JSON: got %q, want %q", api.Error, failed)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(chat.ID); got == nil || got.Error != "" || len(got.Nodes) != 2 {
		t.Errorf("chat after reload: %+v", got)
	}
}

// TestMidStreamErrorKeepsPartialContent covers a generation that errors partway
// through: the content streamed so far is kept as the response, and the error is
// reported through the chat.
func TestMidStreamErrorKeepsPartialContent(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter is not a http.Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for _, data := range []string{
			`{"choices":[{"delta":{"content":"Hello"}}]}`,
			`{"error":{"message":"Compute error."}}`,
		} {
			fmt.Fprintf(w, "data: %s\n\n", data)
			flusher.Flush()
		}
	}))
	defer llm.Close()

	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := NewService(context.Background(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}

	failed := awaitChatError(t, svc, chat.ID)
	if !strings.Contains(failed, "Compute error") {
		t.Errorf("reported error: %q", failed)
	}
	node := svc.GetChat(chat.ID).Node(responseID)
	if node == nil {
		t.Fatal("response dropped from the chat")
	}
	if node.Pending {
		t.Errorf("response still pending: %+v", node)
	}
	if node.Content != "Hello" {
		t.Errorf("content: got %q, want %q", node.Content, "Hello")
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	got := reloaded.GetChat(chat.ID)
	if got == nil {
		t.Fatal("chat not found after reload")
	}
	if got.Error != "" {
		t.Errorf("error persisted to disk: %q", got.Error)
	}
	if kept := unmarshalNodes(t, mustMarshal(t, got)); len(kept) != 3 || kept[2].ID != responseID.String() || kept[2].Content != "Hello" {
		t.Errorf("partial response after reload: %+v", kept)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return data
}

// TestDeleteChatRemovesChat covers deleting a chat through the service: it goes
// away from the service, from the listing, and from the database.
func TestDeleteChatRemovesChat(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newTestService(t, dbPath, personaDir, 50*time.Millisecond)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)

	if err := svc.DeleteChat(chat.ID); err != nil {
		t.Fatal(err)
	}
	if got := svc.GetChat(chat.ID); got != nil {
		t.Errorf("chat after delete: %+v", got)
	}
	for _, summary := range svc.ListChats() {
		if summary.ID == chat.ID {
			t.Error("chat still listed")
		}
	}
	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(chat.ID); got != nil {
		t.Errorf("chat still in the database after delete: %+v", got)
	}

	if err := svc.DeleteChat(uuid.New()); err == nil {
		t.Error("deleting an unknown chat succeeded")
	}
}

// TestDeleteChatDuringGeneration covers deleting a chat while a generation for
// it is in flight: the generation is cancelled and writes nothing back.
func TestDeleteChatDuringGeneration(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newTestService(t, dbPath, personaDir, 50*time.Millisecond)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, _, err = svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.DeleteChat(chat.ID); err != nil {
		t.Fatal(err)
	}

	// Time for the cancelled generation to finish and write, had it written.
	time.Sleep(time.Second)
	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(chat.ID); got != nil {
		t.Errorf("chat was written back after delete during generation: %+v", got)
	}
}

// TestQueuedGenerationsWaitForSlots covers provider.max-concurrency: generations
// beyond the limit wait for a slot rather than failing, and all of them run.
func TestQueuedGenerationsWaitForSlots(t *testing.T) {
	for _, limit := range []int{1, 3} {
		t.Run(fmt.Sprintf("limit=%d", limit), func(t *testing.T) {
			var mu sync.Mutex
			var inFlight, peak int
			llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				inFlight++
				if inFlight > peak {
					peak = inFlight
				}
				mu.Unlock()
				defer func() {
					mu.Lock()
					inFlight--
					mu.Unlock()
				}()

				flusher, ok := w.(http.Flusher)
				if !ok {
					t.Error("ResponseWriter is not a http.Flusher")
					return
				}
				w.Header().Set("Content-Type", "text/event-stream")
				fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hi\"}}]}\n\n")
				flusher.Flush()
				time.Sleep(200 * time.Millisecond)
			}))
			defer llm.Close()

			personaDir := t.TempDir()
			if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
				t.Fatal(err)
			}
			svc, err := NewService(t.Context(), &config.Config{
				Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, MaxConcurrency: limit},
			}, filepath.Join(t.TempDir(), "chats.db"), personaDir, personaDir)
			if err != nil {
				t.Fatal(err)
			}
			defer svc.Shutdown()

			var chats []*Chat
			for range 4 {
				chat, err := svc.CreateChat("test")
				if err != nil {
					t.Fatal(err)
				}
				chats = append(chats, chat)
			}

			responses := map[uuid.UUID]uuid.UUID{}
			for _, chat := range chats {
				_, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", nil, &Model{ID: "test/model"})
				if err != nil {
					t.Fatal(err)
				}
				responses[chat.ID] = responseID
			}
			for _, chat := range chats {
				node := awaitGeneration(t, svc, chat.ID, responses[chat.ID])
				if node.Content != "hi" {
					t.Errorf("response content: got %q, want %q", node.Content, "hi")
				}
				awaitTitle(t, svc, chat.ID)
			}

			if peak != limit {
				t.Errorf("peak concurrent LLM requests: got %d, want %d", peak, limit)
			}
		})
	}
}

// TestStoppedGenerationWhileQueued covers stopping a generation that is waiting
// for a slot: it is finalized with what it has streamed, which is nothing, and its
// request is never sent.
func TestStoppedGenerationWhileQueued(t *testing.T) {
	var requests atomic.Int64
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)

		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("ResponseWriter is not a http.Flusher")
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		for range 2 {
			fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\" chunk\"}}]}\n\n")
			flusher.Flush()
			time.Sleep(300 * time.Millisecond)
		}
	}))
	defer llm.Close()

	personaDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(personaDir, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	dbPath := filepath.Join(t.TempDir(), "chats.db")
	svc, err := NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, MaxConcurrency: 1}}, dbPath, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	running, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, runningResponse, err := svc.Respond(running.ID, running.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	if !awaitCount(t, &requests, 1) {
		t.Fatal("the first generation did not send its request")
	}

	queued, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	_, queuedResponse, err := svc.Respond(queued.ID, queued.Root().ID, "hi", nil, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	time.Sleep(400 * time.Millisecond)
	if got := requests.Load(); got != 1 {
		t.Fatalf("the queued generation sent its request: %d requests", got)
	}

	stopped, err := svc.StopGeneration(queued.ID, queuedResponse)
	if err != nil {
		t.Fatal(err)
	}
	if stopped.Pending || stopped.Content != "" {
		t.Errorf("stopped queued response: %+v", stopped)
	}

	node := awaitGeneration(t, svc, running.ID, runningResponse)
	if node.Content == "" {
		t.Error("the generation holding the slot produced nothing")
	}
	if !awaitCount(t, &requests, 2) {
		t.Error("the title generation for the running chat did not send its request")
	}
	if awaitTitle(t, svc, running.ID) == "" {
		t.Error("the running chat had no title after its title generation")
	}
	if got := svc.GetChat(queued.ID).Node(queuedResponse); got == nil || got.Pending || got.Content != "" {
		t.Errorf("stopped queued response after the slot opened: %+v", got)
	}

	reloaded := newTestService(t, dbPath, personaDir, time.Second)
	if got := reloaded.GetChat(queued.ID).Node(queuedResponse); got == nil || got.Pending || got.Content != "" {
		t.Errorf("stopped queued response after reload: %+v", got)
	}
	if got := reloaded.GetChat(running.ID).Node(runningResponse); got == nil || got.Content == "" {
		t.Errorf("running response after reload: %+v", got)
	}
}

// awaitCount waits for a counter to reach n, reporting whether it did.
func awaitCount(t *testing.T, counter *atomic.Int64, n int64) bool {
	t.Helper()

	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if counter.Load() == n {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return false
}

// TestExportImportRoundTrip covers the JSON exchange format: a chat is exported
// with its images as data URLs and no pending or ephemeral content, and
// importing that export into a fresh service reproduces the chat, keeping its
// ID, where it persists and is listed like any other.
func TestExportImportRoundTrip(t *testing.T) {
	dbPath, personaDir := filepath.Join(t.TempDir(), "chats.db"), t.TempDir()
	svc := newTestService(t, dbPath, personaDir, 50*time.Millisecond)

	chat, err := svc.CreateChat("test")
	if err != nil {
		t.Fatal(err)
	}
	images := []string{"data:image/png;base64,aa=="}
	user, responseID, err := svc.Respond(chat.ID, chat.Root().ID, "hi", images, &Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitGeneration(t, svc, chat.ID, responseID)
	awaitTitle(t, svc, chat.ID)

	if _, err := svc.ExportChat(uuid.New()); !errors.Is(err, ErrChatNotFound) {
		t.Errorf("exporting an unknown chat: %v", err)
	}
	data, err := svc.ExportChat(chat.ID)
	if err != nil {
		t.Fatal(err)
	}

	// The export carries the conversation with its images as data URLs.
	var exported struct {
		ID    string `json:"id"`
		Nodes []struct {
			ID     string   `json:"id"`
			Images []string `json:"images"`
		} `json:"nodes"`
	}
	if err := json.Unmarshal(data, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.ID != chat.ID.String() {
		t.Errorf("exported chat ID: got %q, want %q", exported.ID, chat.ID)
	}
	for _, node := range exported.Nodes {
		if node.ID == user.ID.String() && !reflect.DeepEqual(node.Images, images) {
			t.Errorf("exported user message images: got %q, want %q", node.Images, images)
		}
	}

	// Importing the export into a fresh service reproduces the chat.
	freshDB := filepath.Join(t.TempDir(), "chats.db")
	fresh, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: "http://localhost:1", DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, freshDB, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Shutdown()

	imported, err := fresh.ImportChat(data)
	if err != nil {
		t.Fatal(err)
	}
	original := svc.GetChat(chat.ID)
	if imported.ID != chat.ID {
		t.Errorf("imported chat ID: got %q, want %q", imported.ID, chat.ID)
	}
	if imported.Metadata.Title != original.Metadata.Title {
		t.Errorf("imported title: got %q, want %q", imported.Metadata.Title, original.Metadata.Title)
	}
	if len(imported.Nodes) != len(original.Nodes) {
		t.Fatalf("imported nodes: got %d, want %d", len(imported.Nodes), len(original.Nodes))
	}
	for i, want := range original.Nodes {
		got := imported.Nodes[i]
		if got.ID != want.ID || got.Type != want.Type || got.Content != want.Content ||
			!reflect.DeepEqual(got.Images, want.Images) {
			t.Errorf("imported node %d: got %+v, want %+v", i, got, want)
		}
	}

	// Importing the same chat twice fails, and the imported chat persists and
	// is listed like any other.
	if _, err := fresh.ImportChat(data); !errors.Is(err, ErrChatExists) {
		t.Errorf("importing the same chat twice: %v", err)
	}
	reloaded, err := NewService(t.Context(), &config.Config{Provider: config.Provider{URL: "http://localhost:1", DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, freshDB, personaDir, personaDir)
	if err != nil {
		t.Fatal(err)
	}
	defer reloaded.Shutdown()
	if got := reloaded.GetChat(chat.ID); got == nil || len(got.Nodes) != len(original.Nodes) {
		t.Errorf("imported chat after reload: %+v", got)
	}
	if summaries := reloaded.ListChats(); len(summaries) != 1 || summaries[0].ID != chat.ID {
		t.Errorf("listings after import: %+v", summaries)
	}
}
