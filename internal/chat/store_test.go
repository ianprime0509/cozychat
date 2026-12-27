package chat

import (
	"encoding/json"
	"maps"
	"reflect"
	"testing"

	"uuid"
)

// buildPersistedChat creates a chat with a persona root, a user message with
// images, an assistant response with thinking and a tool call, the tool node
// the call produces, an annotation on the user message, and a selection.
func buildPersistedChat() *Chat {
	chat := newChat(uuid.New(), "A Quiet Room")
	chat.Metadata.Model = "test/model"
	chat.Metadata.ImageModel = "test/image"

	root := &Node{ID: uuid.New(), Type: TypePersona, Content: "You are a test persona."}
	chat.appendNode(nil, root)
	user := &Node{ID: uuid.New(), Type: TypeUser, Content: "hi", Images: []string{"data:image/png;base64,aa=="}}
	chat.appendNode(root, user)
	assistant := &Node{
		ID:        uuid.New(),
		Type:      TypeAssistant,
		Content:   "Hello",
		Thinking:  "Hmm",
		Model:     "test/model",
		ToolCalls: []ToolCall{{ID: "call_1", Name: "create-image", Input: json.RawMessage(`{"prompt":"a room"}`)}},
	}
	chat.appendNode(user, assistant)
	tool := &Node{
		ID:         uuid.New(),
		Type:       TypeTool,
		Content:    "The image was generated successfully.",
		Model:      "test/image",
		ToolCallID: "call_1",
		ToolName:   "create-image",
		Images:     []string{"data:image/png;base64,bb=="},
	}
	chat.appendNode(assistant, tool)
	chat.selectChild(root.ID, user.ID)
	chat.Annotations = []*Annotation{{
		ID:      uuid.New(),
		Type:    AnnotationTypeImage,
		NodeID:  user.ID,
		Content: "data:image/png;base64,cc==",
	}}
	return chat
}

// assertPersistedChat reports whether the chat loaded from the database matches
// want in every field the store carries.
func assertPersistedChat(t *testing.T, got, want *Chat) {
	t.Helper()

	if got == nil {
		t.Fatal("chat not found")
	}
	if got.Metadata.Title != want.Metadata.Title || got.Metadata.Model != want.Metadata.Model ||
		got.Metadata.ImageModel != want.Metadata.ImageModel {
		t.Errorf("metadata: got %+v, want %+v", got.Metadata, want.Metadata)
	}
	if !maps.Equal(got.Metadata.SelectedChildren, want.Metadata.SelectedChildren) {
		t.Errorf("selections: got %v, want %v", got.Metadata.SelectedChildren, want.Metadata.SelectedChildren)
	}
	if len(got.Nodes) != len(want.Nodes) {
		t.Fatalf("nodes: got %d, want %d", len(got.Nodes), len(want.Nodes))
	}
	for i, wantNode := range want.Nodes {
		gotNode := got.Nodes[i]
		if gotNode.ID != wantNode.ID || gotNode.Type != wantNode.Type || gotNode.Content != wantNode.Content ||
			gotNode.Thinking != wantNode.Thinking || gotNode.Model != wantNode.Model ||
			gotNode.ToolCallID != wantNode.ToolCallID || gotNode.ToolName != wantNode.ToolName {
			t.Errorf("node %d: got %+v, want %+v", i, gotNode, wantNode)
		}
		if (wantNode.Parent == nil) != (gotNode.Parent == nil) ||
			(wantNode.Parent != nil && *wantNode.Parent != *gotNode.Parent) {
			t.Errorf("node %d parent: got %v, want %v", i, gotNode.Parent, wantNode.Parent)
		}
		if !reflect.DeepEqual(gotNode.Images, wantNode.Images) {
			t.Errorf("node %d images: got %q, want %q", i, gotNode.Images, wantNode.Images)
		}
		if !reflect.DeepEqual(gotNode.ToolCalls, wantNode.ToolCalls) {
			t.Errorf("node %d tool calls: got %+v, want %+v", i, gotNode.ToolCalls, wantNode.ToolCalls)
		}
	}
	if len(got.Annotations) != len(want.Annotations) {
		t.Fatalf("annotations: got %d, want %d", len(got.Annotations), len(want.Annotations))
	}
	for i, wantAnnotation := range want.Annotations {
		gotAnnotation := got.Annotations[i]
		if gotAnnotation.ID != wantAnnotation.ID || gotAnnotation.Type != wantAnnotation.Type ||
			gotAnnotation.NodeID != wantAnnotation.NodeID || gotAnnotation.Content != wantAnnotation.Content {
			t.Errorf("annotation %d: got %+v, want %+v", i, gotAnnotation, wantAnnotation)
		}
	}
}

func TestStoreRoundTrip(t *testing.T) {
	chat := buildPersistedChat()

	store := openTestStore(t)
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}
	// Saving again without changes writes nothing new.
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}

	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	assertPersistedChat(t, chats[chat.ID.String()], chat)
}

func TestStoreSaveRemovesDeletedContent(t *testing.T) {
	chat := buildPersistedChat()
	user := chat.Children(chat.Root().ID)[0]
	assistant := chat.Children(user.ID)[0]
	tool := chat.Children(assistant.ID)[0]

	store := openTestStore(t)
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}

	// Deleting the tool node and its annotation, and selecting another child
	// of the root, are all written by the next save.
	if err := chat.deleteNode(tool); err != nil {
		t.Fatal(err)
	}
	chat.deleteAnnotation(chat.Annotations[0].ID)
	other := &Node{ID: uuid.New(), Type: TypeUser, Content: "and then"}
	chat.appendNode(chat.Root(), other)
	chat.selectChild(chat.Root().ID, other.ID)
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}

	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	assertPersistedChat(t, chats[chat.ID.String()], chat)
}

func TestStoreDeleteChat(t *testing.T) {
	chat := buildPersistedChat()

	store := openTestStore(t)
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}
	if err := store.DeleteChat(chat.ID); err != nil {
		t.Fatal(err)
	}

	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	if len(chats) != 0 {
		t.Errorf("chats after delete: %+v", chats)
	}
}

func TestStoreInsertChat(t *testing.T) {
	chat := buildPersistedChat()

	store := openTestStore(t)
	if err := store.InsertChat(chat); err != nil {
		t.Fatal(err)
	}

	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	assertPersistedChat(t, chats[chat.ID.String()], chat)

	// An inserted chat saves like any other: a node appended afterwards is
	// written by the next save.
	extra := &Node{ID: uuid.New(), Type: TypeUser, Content: "and then"}
	chat.appendNode(chat.Root(), extra)
	if err := store.SaveChat(chat); err != nil {
		t.Fatal(err)
	}
	chats, err = store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	assertPersistedChat(t, chats[chat.ID.String()], chat)
}
