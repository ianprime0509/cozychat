package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"ianjohnson.dev/cozychat/internal/config"
)

func newTestProvider(url string, maxConcurrency int) *Provider {
	return New(config.Provider{URL: url, MaxConcurrency: maxConcurrency})
}

func TestDefaultConcurrency(t *testing.T) {
	if got := cap(newTestProvider("http://localhost", 0).slots); got != DefaultMaxConcurrency {
		t.Errorf("concurrency limit for unset setting: got %d, want %d", got, DefaultMaxConcurrency)
	}
	if got := cap(newTestProvider("http://localhost", 3).slots); got != 3 {
		t.Errorf("concurrency limit for set setting: got %d, want 3", got)
	}
}

func TestTrailingSlashTrimmed(t *testing.T) {
	if got := newTestProvider("http://localhost:1234///", 1).baseURL; got != "http://localhost:1234" {
		t.Errorf("base URL: got %q, want %q", got, "http://localhost:1234")
	}
}

func TestStreamTextAndReasoning(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"think"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Hello"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"reasoning_content":"more","reasoning":"ignored","content":" world"}}]}`+"\n\n")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	var chunks []Chunk
	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", nil, nil, "", func(c Chunk) bool {
		chunks = append(chunks, c)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	// reasoning_content takes precedence over reasoning in a delta.
	want := []Chunk{
		{Type: ChunkReasoning, Text: "think"},
		{Type: ChunkText, Text: "Hello"},
		{Type: ChunkReasoning, Text: "more"},
		{Type: ChunkText, Text: " world"},
	}
	if !reflect.DeepEqual(chunks, want) {
		t.Errorf("chunks: got %+v, want %+v", chunks, want)
	}
}

func TestStreamSplitToolCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{\"prompt\":"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"hi\"}"}}]}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
	}))
	defer srv.Close()

	var chunks []Chunk
	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", nil, nil, "", func(c Chunk) bool {
		chunks = append(chunks, c)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	want := []Chunk{{Type: ChunkToolCall, ToolCallID: "call_1", ToolName: "create-image", ToolInput: json.RawMessage(`{"prompt":"hi"}`)}}
	if !reflect.DeepEqual(chunks, want) {
		t.Errorf("chunks: got %+v, want %+v", chunks, want)
	}
}

func TestStreamToolCallFlushedAtEOF(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{}"}}]}}]}`+"\n\n")
	}))
	defer srv.Close()

	var chunks []Chunk
	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", nil, nil, "", func(c Chunk) bool {
		chunks = append(chunks, c)
		return true
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(chunks) != 1 || chunks[0].Type != ChunkToolCall || chunks[0].ToolCallID != "call_1" {
		t.Errorf("chunks: got %+v, want one tool call", chunks)
	}
}

func TestStreamHTTPError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		fmt.Fprint(w, `{"error":{"message":"The model 'test/model' does not exist"}}`)
	}))
	defer srv.Close()

	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", nil, nil, "", func(Chunk) bool { return true })
	if err == nil || !strings.Contains(err.Error(), "does not exist") {
		t.Errorf("error: got %v, want it to mention the missing model", err)
	}
}

func TestStreamMidStreamError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"choices":[{"delta":{"content":"Hello"}}]}`+"\n\n")
		fmt.Fprint(w, `data: {"error":{"message":"Compute error."}}`+"\n\n")
	}))
	defer srv.Close()

	var chunks []Chunk
	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", nil, nil, "", func(c Chunk) bool {
		chunks = append(chunks, c)
		return true
	})
	if err == nil || !strings.Contains(err.Error(), "Compute error") {
		t.Errorf("error: got %v, want it to mention the compute error", err)
	}
	if len(chunks) != 1 || chunks[0].Text != "Hello" {
		t.Errorf("chunks before the error: got %+v", chunks)
	}
}

func TestStreamRequestShape(t *testing.T) {
	var got struct {
		Model      string          `json:"model"`
		Stream     bool            `json:"stream"`
		ToolChoice json.RawMessage `json:"tool_choice"`
		Messages   []struct {
			Role    string `json:"role"`
			Content any    `json:"content"`
		} `json:"messages"`
		Tools []struct {
			Type     string `json:"type"`
			Function struct {
				Name string `json:"name"`
			} `json:"function"`
		} `json:"tools"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", []Message{
		{Role: RoleUser, Content: []Part{{Kind: PartText, Text: "hi"}, {Kind: PartImage, ImageURL: "data:image/png;base64,aa=="}}},
		{Role: RoleTool, Content: []Part{{Kind: PartToolResult, ToolCallID: "call_1", ToolOutput: "done"}}},
	}, []Tool{{Name: "create-image"}}, "create-image", func(Chunk) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != "test/model" || !got.Stream {
		t.Errorf("request: got model=%q stream=%v", got.Model, got.Stream)
	}
	if !strings.Contains(string(got.ToolChoice), `"create-image"`) {
		t.Errorf("tool_choice: got %s, want it to name create-image", got.ToolChoice)
	}
	if len(got.Tools) != 1 || got.Tools[0].Function.Name != "create-image" {
		t.Errorf("tools: got %+v", got.Tools)
	}
	if len(got.Messages) != 2 || got.Messages[0].Role != "user" || got.Messages[1].Role != "tool" {
		t.Errorf("messages: got %+v", got.Messages)
	}
}

func TestStreamRequestIncludesReasoningContent(t *testing.T) {
	var got struct {
		Messages []struct {
			Role             string  `json:"role"`
			ReasoningContent *string `json:"reasoning_content"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", []Message{
		{Role: RoleAssistant, Content: []Part{{Kind: PartText, Text: "hi"}}, Reasoning: "secret"},
		{Role: RoleUser, Content: []Part{{Kind: PartText, Text: "again"}}},
	}, nil, "", func(Chunk) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Messages) != 2 || got.Messages[0].ReasoningContent == nil || *got.Messages[0].ReasoningContent != "secret" || got.Messages[1].ReasoningContent != nil {
		t.Errorf("reasoning_content: %+v", got.Messages)
	}
}

func TestGenerateImage(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sdapi/v1/txt2img" {
			t.Errorf("path: got %q, want /sdapi/v1/txt2img", r.URL.Path)
		}
		var req struct {
			Model  string `json:"model"`
			Width  int    `json:"width"`
			Height int    `json:"height"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		if req.Model != "test/image" || req.Width != 1024 || req.Height != 1024 {
			t.Errorf("request: got %+v", req)
		}
		fmt.Fprint(w, `{"images":["aW1hZ2U="]}`)
	}))
	defer srv.Close()

	got, err := newTestProvider(srv.URL, 1).GenerateImage(context.Background(), "test/image", ImageRequest{Prompt: "a knight", Width: 1024, Height: 1024})
	if err != nil {
		t.Fatal(err)
	}
	if got != "data:image/png;base64,aW1hZ2U=" {
		t.Errorf("image: got %q", got)
	}
}

func TestGenerateImageError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	_, err := newTestProvider(srv.URL, 1).GenerateImage(context.Background(), "test/image", ImageRequest{Width: 1, Height: 1})
	if err == nil || !strings.Contains(err.Error(), "generate image") {
		t.Errorf("error: got %v, want it to mention generate image", err)
	}
}

func TestModelSupportsImages(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[
			{"id":"vision-model","capabilities":{"vision":true}},
			{"id":"plain-model"}
		]}`)
	}))
	defer srv.Close()

	p := newTestProvider(srv.URL, 1)
	for _, tc := range []struct {
		model string
		want  bool
	}{
		{model: "vision-model", want: true},
		{model: "plain-model", want: false},
		{model: "unknown-model", want: false},
	} {
		got, err := p.ModelSupportsImages(context.Background(), tc.model)
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Errorf("ModelSupportsImages(%q): got %v, want %v", tc.model, got, tc.want)
		}
	}
}

func TestStreamToolResultWithImage(t *testing.T) {
	var got struct {
		Messages []struct {
			Role    string          `json:"role"`
			Content json.RawMessage `json:"content"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
			t.Errorf("decode request: %v", err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	err := newTestProvider(srv.URL, 1).Stream(t.Context(), "test/model", []Message{
		{Role: RoleTool, Content: []Part{
			{Kind: PartToolResult, ToolCallID: "call_1", ToolOutput: "done"},
			{Kind: PartImage, ImageURL: "data:image/png;base64,aa=="},
		}},
	}, nil, "", func(Chunk) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL *struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if len(got.Messages) != 1 || json.Unmarshal(got.Messages[0].Content, &parts) != nil {
		t.Fatalf("tool message: %+v", got.Messages)
	}
	if len(parts) != 2 || parts[0].Type != "text" || parts[0].Text != "done" ||
		parts[1].Type != "image_url" || parts[1].ImageURL == nil || parts[1].ImageURL.URL != "data:image/png;base64,aa==" {
		t.Errorf("tool result parts: %+v", parts)
	}
}

func TestListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"data":[
			{"id":"vision-model","capabilities":{"vision":true}},
			{"id":"plain-model"}
		]}`)
	}))
	defer srv.Close()

	models, err := newTestProvider(srv.URL, 1).ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []ModelInfo{{ID: "vision-model", SupportsImages: true}, {ID: "plain-model"}}
	if !reflect.DeepEqual(models, want) {
		t.Errorf("models: got %+v, want %+v", models, want)
	}
}
