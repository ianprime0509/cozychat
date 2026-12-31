package server

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"uuid"

	"ianjohnson.dev/cozychat/internal/chat"
	"ianjohnson.dev/cozychat/internal/config"
)

// TestGenerateTitleRoute covers the endpoints that title a chat through the API:
// setting a title, and having the LLM generate one, which reports the pending
// message whose reply becomes the title.
func TestGenerateTitleRoute(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"A Quiet Room\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := chat.NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	ts := httptest.NewServer(New(svc, personas, nil).Handler())
	defer ts.Close()

	created := requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats", `{"persona":"test"}`)
	id := uuid.MustParse(created.ID)

	// A title set by hand keeps the chat from generating one on its own, leaving
	// this request as the only source of the title the LLM gives.
	set := requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats/"+created.ID+"/title", `{"title":"An Explicit Title"}`)
	if set.Metadata.Title != "An Explicit Title" {
		t.Errorf("chat after setting a title: %+v", set)
	}

	_, responseID, err := svc.Respond(id, svc.GetChat(id).Root().ID, "hi", nil, &chat.Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitNode(t, svc, id, responseID)

	pending := requestJSON[nodeDTO](t, ts, http.MethodPost, "/api/chats/"+created.ID+"/title/generate", `{}`)
	if pending.Type != "assistant" || !pending.Pending {
		t.Errorf("generated title message: got %+v, want a pending assistant message", pending)
	}

	awaitChatTitle(t, svc, id, "A Quiet Room")

	// The title exchange is ephemeral: it is out of the chat once the title
	// has landed.
	if !awaitWithin(func() bool { return svc.GetNode(id, uuid.MustParse(pending.ID)) == nil }) {
		t.Errorf("the title response was kept in the chat: %s", pending.ID)
	}

	if got := requestJSON[chatDTO](t, ts, http.MethodGet, "/api/chats/"+created.ID, ""); got.Metadata.Title != "A Quiet Room" {
		t.Errorf("chat JSON after generating a title: %+v", got)
	}
}

// TestIllustrateRoute covers the endpoints that illustrate a chat and delete an
// annotation: illustrating reports the pending message whose tool call
// generates the illustration, and the chat carries an image annotation for it,
// attached to the message illustrated. Deleting the annotation removes it from
// the chat.
func TestIllustrateRoute(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		if r.URL.Path == "/sdapi/v1/txt2img" {
			fmt.Fprint(w, `{"images":["aW1hZ2U="]}`)
			return
		}
		var request struct {
			ToolChoice json.RawMessage `json:"tool_choice"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode LLM request: %v", err)
			return
		}
		if len(request.ToolChoice) > 0 {
			fmt.Fprint(w, `data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"create-image","arguments":"{\"prompt\":\"a knight\",\"aspect_ratio\":\"1:1\"}"}}]}}]}`+"\n\n")
			flusher.Flush()
			fmt.Fprint(w, `data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}]}`+"\n\n")
			flusher.Flush()
			return
		}
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"A Quiet Room\"}}]}\n\n")
		flusher.Flush()
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := chat.NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}, DefaultImageModel: "test/image"}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	ts := httptest.NewServer(New(svc, personas, nil).Handler())
	defer ts.Close()

	created := requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats", `{"persona":"test"}`)
	id := uuid.MustParse(created.ID)

	// A title set by hand keeps the chat from generating one on its own.
	requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats/"+created.ID+"/title", `{"title":"An Explicit Title"}`)

	_, responseID, err := svc.Respond(id, svc.GetChat(id).Root().ID, "hi", nil, &chat.Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitNode(t, svc, id, responseID)

	pending := requestJSON[nodeDTO](t, ts, http.MethodPost, "/api/chats/"+created.ID+"/illustrate", `{"guidance":"a knight"}`)
	if pending.Type != "assistant" || !pending.Pending {
		t.Errorf("illustration message: got %+v, want a pending assistant message", pending)
	}

	if !awaitWithin(func() bool {
		annotations := svc.GetChat(id).Annotations
		return len(annotations) == 1 && !annotations[0].Pending && annotations[0].Content == "data:image/png;base64,aW1hZ2U="
	}) {
		t.Fatal("the illustration annotation did not complete with the image")
	}

	c := svc.GetChat(id)
	annotation := c.Annotations[0]
	if annotation.Type != "image" || annotation.NodeID != responseID {
		t.Errorf("annotation: %+v", annotation)
	}

	// The illustration exchange is ephemeral: it is out of the chat once the
	// image has landed.
	if !awaitWithin(func() bool { return svc.GetNode(id, uuid.MustParse(pending.ID)) == nil }) {
		t.Errorf("the illustration response was kept in the chat: %s", pending.ID)
	}

	got := requestJSON[chatDTO](t, ts, http.MethodGet, "/api/chats/"+created.ID, "")
	if len(got.Annotations) != 1 || got.Annotations[0].NodeID != responseID.String() || got.Annotations[0].Pending {
		t.Errorf("chat JSON after illustrating: %+v", got.Annotations)
	}

	// The illustration is reported as a reference to the image the annotation
	// holds, which the endpoint serves.
	got = requestJSON[chatDTO](t, ts, http.MethodGet, "/api/chats/"+created.ID, "")
	if len(got.Annotations) != 1 || got.Annotations[0].Content != "ref:0" {
		t.Errorf("annotation after illustrating: %+v", got.Annotations)
	}
	served := requestImage(t, ts, "/api/chats/"+created.ID+"/images/"+annotation.ID.String()+"/0")
	if served.statusCode != http.StatusOK || served.contentType != "image/png" || string(served.data) != "image" {
		t.Errorf("annotation image: %+v", served)
	}

	deleted := requestJSON[chatDTO](t, ts, http.MethodDelete, "/api/chats/"+created.ID+"/annotations/"+annotation.ID.String(), "")
	if len(deleted.Annotations) != 0 {
		t.Errorf("chat after deleting the annotation: %+v", deleted.Annotations)
	}
	got = requestJSON[chatDTO](t, ts, http.MethodGet, "/api/chats/"+created.ID, "")
	if len(got.Annotations) != 0 {
		t.Errorf("chat JSON after deleting the annotation: %+v", got.Annotations)
	}

	// The node-scoped route illustrates up to the given message.
	pending = requestJSON[nodeDTO](t, ts, http.MethodPost, "/api/chats/"+created.ID+"/nodes/"+responseID.String()+"/illustrate", `{"guidance":"a knight"}`)
	if pending.Type != "assistant" || !pending.Pending {
		t.Errorf("node illustration message: got %+v, want a pending assistant message", pending)
	}
	if !awaitWithin(func() bool {
		annotations := svc.GetChat(id).Annotations
		return len(annotations) == 1 && !annotations[0].Pending && annotations[0].NodeID == responseID
	}) {
		t.Errorf("node illustration annotation: %+v", svc.GetChat(id).Annotations)
	}
}

// TestImageRoute covers the image endpoint: a chat reports a node's images and
// an annotation's content as references, and the endpoint serves the image a
// reference names either whole or as a preview of it, cached for good.
func TestImageRoute(t *testing.T) {
	// An image far larger than a preview, so that a preview is measurably smaller
	// and its dimensions are worth checking.
	var full bytes.Buffer
	if err := png.Encode(&full, image.NewRGBA(image.Rect(0, 0, 512, 256))); err != nil {
		t.Fatal(err)
	}

	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := chat.NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	ts := httptest.NewServer(New(svc, personas, nil).Handler())
	defer ts.Close()

	created := requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats", `{"persona":"test"}`)
	id := uuid.MustParse(created.ID)

	attached := "data:image/png;base64," + base64.StdEncoding.EncodeToString(full.Bytes())
	user, responseID, err := svc.Respond(id, svc.GetChat(id).Root().ID, "hi", []string{attached}, &chat.Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitNode(t, svc, id, responseID)

	got := requestJSON[chatDTO](t, ts, http.MethodGet, "/api/chats/"+created.ID, "")
	for _, node := range got.Nodes {
		if node.ID == user.ID.String() && !reflect.DeepEqual(node.Images, []string{"ref:0"}) {
			t.Errorf("user message images: got %q, want a reference to the attached image", node.Images)
		}
	}

	imagePath := "/api/chats/" + created.ID + "/images/" + user.ID.String() + "/"
	served := requestImage(t, ts, imagePath+"0")
	if served.statusCode != http.StatusOK {
		t.Fatalf("image: %d", served.statusCode)
	}
	if served.contentType != "image/png" || served.cacheControl != "public, max-age=31536000, immutable" {
		t.Errorf("image headers: content type %q, cache control %q", served.contentType, served.cacheControl)
	}
	if !bytes.Equal(served.data, full.Bytes()) {
		t.Errorf("image content: got %d bytes, want the %d attached", len(served.data), full.Len())
	}

	previewed := requestImage(t, ts, imagePath+"0?mode=preview")
	preview, _, err := image.Decode(bytes.NewReader(previewed.data))
	if err != nil {
		t.Fatalf("decode preview: %v", err)
	}
	if bounds := preview.Bounds(); bounds.Dx() != 256 || bounds.Dy() != 128 {
		t.Errorf("preview dimensions: got %v, want 256x128", bounds.Dx())
	}
	if len(previewed.data) >= len(served.data) {
		t.Errorf("preview: got %d bytes, want fewer than the %d of the image", len(previewed.data), len(served.data))
	}

	if missing := requestImage(t, ts, imagePath+"1"); missing.statusCode != http.StatusNotFound {
		t.Errorf("image beyond a message's images: %d", missing.statusCode)
	}
}

type chatDTO struct {
	ID       string `json:"id"`
	Metadata struct {
		Title string `json:"title"`
	} `json:"metadata"`
	Nodes       []nodeDTO       `json:"nodes"`
	Annotations []annotationDTO `json:"annotations"`
}

type annotationDTO struct {
	ID      string `json:"id"`
	Type    string `json:"type"`
	NodeID  string `json:"nodeId"`
	Content string `json:"content"`
	Pending bool   `json:"pending"`
}

type nodeDTO struct {
	ID      string   `json:"id"`
	Type    string   `json:"type"`
	Content string   `json:"content"`
	Parent  string   `json:"parent"`
	Images  []string `json:"images"`
	Pending bool     `json:"pending"`
}

// requestJSON sends an API request with a JSON body, which may be empty for GET,
// and decodes the JSON object it returns.
func requestJSON[T any](t *testing.T, ts *httptest.Server, method, path, body string) T {
	t.Helper()

	req, err := http.NewRequest(method, ts.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")

	res, err := ts.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: %s", method, path, res.Status)
	}

	var out T
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// imageResponse is an API response carrying an image.
type imageResponse struct {
	statusCode   int
	contentType  string
	cacheControl string
	data         []byte
}

// requestImage sends an API request expecting an image and reports what comes
// back, whatever its status.
func requestImage(t *testing.T, ts *httptest.Server, path string) imageResponse {
	t.Helper()

	res, err := ts.Client().Get(ts.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()

	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return imageResponse{
		statusCode:   res.StatusCode,
		contentType:  res.Header.Get("Content-Type"),
		cacheControl: res.Header.Get("Cache-Control"),
		data:         data,
	}
}

// awaitNode waits for a generation to finish, so that its last writes land before
// the test's temporary directories are removed.
func awaitNode(t *testing.T, svc *chat.Service, chatID, nodeID uuid.UUID) {
	t.Helper()

	if !awaitWithin(func() bool {
		node := svc.GetNode(chatID, nodeID)
		return node != nil && !node.Pending
	}) {
		t.Fatal("generation did not finish")
	}
}

// awaitChatTitle waits for a chat's title to become want.
func awaitChatTitle(t *testing.T, svc *chat.Service, chatID uuid.UUID, want string) {
	t.Helper()

	if !awaitWithin(func() bool {
		chat := svc.GetChat(chatID)
		return chat != nil && chat.Metadata.Title == want
	}) {
		t.Fatalf("title did not become %q", want)
	}
}

// awaitWithin reports whether condition became true within 10 seconds.
func awaitWithin(condition func() bool) bool {
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		if condition() {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return false
}

// TestExportImportRoute covers the export and import endpoints: a chat is
// exported in the JSON exchange format, and importing that export into another
// server reproduces the chat, keeping its ID. Importing it a second time is
// refused.
func TestExportImportRoute(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"Hello\"}}]}\n\n")
		w.(http.Flusher).Flush()
	}))
	defer llm.Close()

	personas := t.TempDir()
	if err := os.WriteFile(filepath.Join(personas, "test.md"), []byte("You are a test persona."), 0o644); err != nil {
		t.Fatal(err)
	}
	svc, err := chat.NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	ts := httptest.NewServer(New(svc, personas, nil).Handler())
	defer ts.Close()

	created := requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats", `{"persona":"test"}`)
	id := uuid.MustParse(created.ID)

	user, responseID, err := svc.Respond(id, svc.GetChat(id).Root().ID, "hi", nil, &chat.Model{ID: "test/model"})
	if err != nil {
		t.Fatal(err)
	}
	awaitNode(t, svc, id, responseID)

	// The export serves the chat in the JSON exchange format, as an attachment.
	res, err := ts.Client().Get(ts.URL + "/api/chats/" + created.ID + "/export")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("export: %s", res.Status)
	}
	if got := res.Header.Get("Content-Disposition"); !strings.Contains(got, created.ID+".json") {
		t.Errorf("export content disposition: %q", got)
	}
	data, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	var exported chatDTO
	if err := json.Unmarshal(data, &exported); err != nil {
		t.Fatal(err)
	}
	if exported.ID != created.ID || len(exported.Nodes) != 3 {
		t.Errorf("exported chat: %+v", exported)
	}
	for _, node := range exported.Nodes {
		if node.ID == user.ID.String() && node.Type != "user" {
			t.Errorf("exported user message: %+v", node)
		}
	}

	// Importing the export into another server reproduces the chat, keeping its
	// ID.
	other, err := chat.NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, filepath.Join(t.TempDir(), "chats.db"), personas, personas)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Shutdown()
	otherTS := httptest.NewServer(New(other, personas, nil).Handler())
	defer otherTS.Close()

	imported := requestJSON[chatDTO](t, otherTS, http.MethodPost, "/api/chats/import", string(data))
	if imported.ID != created.ID || len(imported.Nodes) != 3 {
		t.Errorf("imported chat: %+v", imported)
	}
	if got := requestJSON[chatDTO](t, otherTS, http.MethodGet, "/api/chats/"+created.ID, ""); len(got.Nodes) != 3 {
		t.Errorf("imported chat after reload: %+v", got)
	}

	// Importing the same chat a second time is refused.
	req, err := http.NewRequest(http.MethodPost, otherTS.URL+"/api/chats/import", strings.NewReader(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	dup, err := otherTS.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer dup.Body.Close()
	if dup.StatusCode != http.StatusConflict {
		t.Errorf("importing the same chat twice: %s", dup.Status)
	}
}

// TestCreateChatWithCustomDefinitionRoute covers creating a chat with a
// persona definition supplied directly, without a persona file.
func TestCreateChatWithCustomDefinitionRoute(t *testing.T) {
	llm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer llm.Close()

	svc, err := chat.NewService(t.Context(),
		&config.Config{Provider: config.Provider{URL: llm.URL, DefaultModel: &config.Model{ID: "test/model", PreserveReasoning: true}}}, filepath.Join(t.TempDir(), "chats.db"), t.TempDir(), t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Shutdown()

	ts := httptest.NewServer(New(svc, t.TempDir(), nil).Handler())
	defer ts.Close()

	created := requestJSON[chatDTO](t, ts, http.MethodPost, "/api/chats", `{"definition":"You are a pirate."}`)
	if len(created.Nodes) != 1 || created.Nodes[0].Type != "persona" || created.Nodes[0].Content != "You are a pirate." {
		t.Errorf("custom persona chat: %+v", created)
	}
}
