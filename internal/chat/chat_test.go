package chat

import (
	"encoding/json"
	"maps"
	"path/filepath"
	"testing"

	"uuid"
)

func ids(ns []*Node) []string {
	var out []string
	for _, n := range ns {
		out = append(out, n.ID.String())
	}
	return out
}

func selectedChildren(t *testing.T, c *Chat) map[string]string {
	t.Helper()
	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Metadata struct {
			SelectedChildren map[string]string `json:"selectedChildren"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got.Metadata.SelectedChildren
}

// buildTree creates a chat where the persona root has children a and b (a
// first), and a has child c, with no child selected.
func buildTree(t *testing.T) (chat *Chat, root, a, b, cChild *Node) {
	t.Helper()
	chat = newChat(uuid.New(), "Untitled")
	root = &Node{ID: uuid.New(), Type: TypePersona}
	chat.appendNode(nil, root)
	a = &Node{ID: uuid.New(), Type: TypeUser}
	chat.appendNode(root, a)
	b = &Node{ID: uuid.New(), Type: TypeUser}
	chat.appendNode(root, b)
	cChild = &Node{ID: uuid.New(), Type: TypeAssistant}
	chat.appendNode(a, cChild)
	chat.Metadata.SelectedChildren = map[uuid.UUID]uuid.UUID{}
	return
}

func TestVisiblePathSelections(t *testing.T) {
	c, root, a, b, ca := buildTree(t)

	c.selectChild(root.ID, a.ID)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a, ca}); !equal(got, want) {
		t.Errorf("selected a: got %v, want %v", got, want)
	}

	c.selectChild(root.ID, b.ID)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, b}); !equal(got, want) {
		t.Errorf("selected b: got %v, want %v", got, want)
	}

	// With nothing selected, the path continues down the first child.
	c.Metadata.SelectedChildren = map[uuid.UUID]uuid.UUID{}
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a, ca}); !equal(got, want) {
		t.Errorf("nothing selected: got %v, want %v", got, want)
	}
}

func TestAppendSelectsNodeOnPath(t *testing.T) {
	c, root, a, b, _ := buildTree(t)
	c.selectChild(root.ID, a.ID)

	// Appending under a node on the visible path makes it the displayed child.
	d := &Node{ID: uuid.New(), Type: TypeUser}
	c.appendNode(a, d)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a, d}); !equal(got, want) {
		t.Errorf("append under path: got %v, want %v", got, want)
	}

	// Appending under a node off the visible path selects nothing.
	e := &Node{ID: uuid.New(), Type: TypeUser}
	c.appendNode(b, e)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a, d}); !equal(got, want) {
		t.Errorf("append off path: got %v, want %v", got, want)
	}
}

func TestSelectionsSurviveBranchSwitches(t *testing.T) {
	c, root, a, b, _ := buildTree(t)
	c.selectChild(root.ID, a.ID)

	// A fork under a selects the new child, and switching back to a shows it.
	d := &Node{ID: uuid.New(), Type: TypeAssistant}
	c.appendNode(a, d)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a, d}); !equal(got, want) {
		t.Errorf("fork under a: got %v, want %v", got, want)
	}

	// A fork at the root shows the new child, but the selection under a is kept.
	e := &Node{ID: uuid.New(), Type: TypeUser}
	c.appendNode(root, e)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, e}); !equal(got, want) {
		t.Errorf("fork at root: got %v, want %v", got, want)
	}

	c.selectChild(root.ID, a.ID)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a, d}); !equal(got, want) {
		t.Errorf("back to a: got %v, want %v", got, want)
	}

	c.selectChild(root.ID, b.ID)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, b}); !equal(got, want) {
		t.Errorf("back to b: got %v, want %v", got, want)
	}
}

func TestDeleteForgetsSelections(t *testing.T) {
	c, root, a, _, ca := buildTree(t)
	c.selectChild(root.ID, a.ID)

	// Deleting a leaf on the visible path keeps the selection that named it,
	// since a is still a branch point.
	if err := c.deleteNode(ca); err != nil {
		t.Fatal(err)
	}
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, a}); !equal(got, want) {
		t.Errorf("delete leaf on path: got %v, want %v", got, want)
	}
	if got, want := selectedChildren(t, c), map[string]string{root.ID.String(): a.ID.String()}; !maps.Equal(got, want) {
		t.Errorf("selections after leaf delete: got %v, want %v", got, want)
	}

	// Deleting a node on the visible path forgets the selection that named it,
	// so the path continues down the first remaining child.
	c2, root2, a2, b2, _ := buildTree(t)
	c2.selectChild(root2.ID, a2.ID)
	if err := c2.deleteNode(a2); err != nil {
		t.Fatal(err)
	}
	if got, want := ids(c2.VisiblePath()), ids([]*Node{root2, b2}); !equal(got, want) {
		t.Errorf("delete on path: got %v, want %v", got, want)
	}
	if got, want := selectedChildren(t, c2), map[string]string{}; !maps.Equal(got, want) {
		t.Errorf("selections after on-path delete: got %v, want %v", got, want)
	}
}

func TestMarshalIncludesPending(t *testing.T) {
	c := newChat(uuid.New(), "Untitled")
	root := &Node{ID: uuid.New(), Type: TypePersona}
	c.appendNode(nil, root)
	pending := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true}
	c.appendNode(root, pending)

	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	got := unmarshalNodes(t, data)
	if len(got) != 2 {
		t.Fatalf("pending node missing from API JSON: %d nodes", len(got))
	}
	if !got[1].Pending || got[1].ID != pending.ID.String() {
		t.Errorf("pending node misreported: %+v", got[1])
	}
}

// openTestStore opens a store in a temporary directory, for tests that save
// and reload chats.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	store, err := OpenStore(filepath.Join(t.TempDir(), "chats.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	return store
}

func TestSaveSkipsPending(t *testing.T) {
	c := newChat(uuid.New(), "Untitled")
	root := &Node{ID: uuid.New(), Type: TypePersona}
	c.appendNode(nil, root)
	pending := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true}
	c.appendNode(root, pending)

	store := openTestStore(t)
	if err := store.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	got := chats[c.ID.String()]
	if got == nil {
		t.Fatal("chat not found after save")
	}
	if len(got.Nodes) != 1 || got.Nodes[0].ID != root.ID {
		t.Errorf("pending node was saved: %+v", got.Nodes)
	}
}

func TestEphemeralNodes(t *testing.T) {
	c := newChat(uuid.New(), "Untitled")
	root := &Node{ID: uuid.New(), Type: TypePersona}
	c.appendNode(nil, root)
	system := &Node{ID: uuid.New(), Type: TypeSystem, Content: titleInstruction, Ephemeral: true}
	c.appendNode(root, system)
	response := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true, Ephemeral: true}
	c.appendNode(system, response)

	// Ephemeral nodes are findable in the chat and reported by the API, but
	// they are out of the tree: the visible path stops at their parent, and a
	// real message appended afterwards is still the displayed child.
	if got, want := ids(c.VisiblePath()), ids([]*Node{root}); !equal(got, want) {
		t.Errorf("visible path: got %v, want %v", got, want)
	}
	if c.Node(response.ID) == nil {
		t.Fatal("ephemeral node not findable in the chat")
	}
	user := &Node{ID: uuid.New(), Type: TypeUser}
	c.appendNode(root, user)
	if got, want := ids(c.VisiblePath()), ids([]*Node{root, user}); !equal(got, want) {
		t.Errorf("visible path after a real append: got %v, want %v", got, want)
	}

	data, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if got := unmarshalNodes(t, data); len(got) != 4 || !got[1].Ephemeral || !got[2].Ephemeral {
		t.Errorf("ephemeral nodes missing from API JSON: %+v", got)
	}

	store := openTestStore(t)
	if err := store.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	got := chats[c.ID.String()]
	if got == nil {
		t.Fatal("chat not found after save")
	}
	if len(got.Nodes) != 2 || got.Nodes[0].ID != root.ID || got.Nodes[1].ID != user.ID {
		t.Errorf("ephemeral nodes were saved: %+v", got.Nodes)
	}
}

func TestSaveSkipsPendingAnnotation(t *testing.T) {
	c := newChat(uuid.New(), "Untitled")
	root := &Node{ID: uuid.New(), Type: TypePersona}
	c.appendNode(nil, root)
	done := &Annotation{ID: uuid.New(), Type: AnnotationTypeImage, NodeID: root.ID, Content: "data:image/png;base64,aW1hZ2U="}
	pending := &Annotation{ID: uuid.New(), Type: AnnotationTypeImage, NodeID: root.ID, Pending: true}
	c.Annotations = []*Annotation{done, pending}

	store := openTestStore(t)
	if err := store.SaveChat(c); err != nil {
		t.Fatal(err)
	}
	chats, err := store.LoadChats()
	if err != nil {
		t.Fatal(err)
	}
	got := chats[c.ID.String()]
	if got == nil {
		t.Fatal("chat not found after save")
	}
	if len(got.Annotations) != 1 || got.Annotations[0].ID != done.ID {
		t.Errorf("pending annotation was saved: %+v", got.Annotations)
	}
}

func TestDeleteRemovesAnnotations(t *testing.T) {
	c, root, a, _, ca := buildTree(t)
	onA := &Annotation{ID: uuid.New(), Type: AnnotationTypeImage, NodeID: a.ID, Content: "data:image/png;base64,aW1hZ2U="}
	onCa := &Annotation{ID: uuid.New(), Type: AnnotationTypeImage, NodeID: ca.ID}
	onRoot := &Annotation{ID: uuid.New(), Type: AnnotationTypeImage, NodeID: root.ID}
	c.Annotations = []*Annotation{onA, onCa, onRoot}

	if err := c.deleteNode(ca); err != nil {
		t.Fatal(err)
	}
	if len(c.Annotations) != 2 || c.Annotations[0] != onA || c.Annotations[1] != onRoot {
		t.Errorf("annotations after deleting a node: %+v", c.Annotations)
	}
}

type nodeDTO struct {
	ID        string `json:"id"`
	Type      string `json:"type"`
	Parent    string `json:"parent"`
	Content   string `json:"content"`
	Thinking  string `json:"thinking"`
	Pending   bool   `json:"pending"`
	Ephemeral bool   `json:"ephemeral"`
}

func unmarshalNodes(t *testing.T, data []byte) []nodeDTO {
	t.Helper()
	var got struct {
		Nodes []nodeDTO `json:"nodes"`
	}
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	return got.Nodes
}

func TestModelJSONForms(t *testing.T) {
	var m Model
	if err := json.Unmarshal([]byte(`"test/model"`), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "test/model" || m.PreserveReasoning {
		t.Errorf("string model: got %+v, want id test/model preserve false", m)
	}
	if err := json.Unmarshal([]byte(`{"id":"test/model","preserveReasoning":true}`), &m); err != nil {
		t.Fatal(err)
	}
	if m.ID != "test/model" || !m.PreserveReasoning {
		t.Errorf("object model: got %+v, want preserve true", m)
	}
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != `{"id":"test/model","preserveReasoning":true}` {
		t.Errorf("marshaled model: got %s, want object form", data)
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
