// Package chat models chats as trees of immutable content nodes plus mutable
// metadata, persisted in a SQLite database.
//
// The content tree supports only two operations: appending a node as a child of
// an existing node, and deleting a node along with its children. Nodes are
// immutable once created: "editing" a node means appending a copy with updated
// content as a sibling.
//
// Annotations are content attached to a node without being part of the tree,
// such as the image of an /illustrate command. They are stored and persisted
// alongside the chat, and pending ones exist only in memory, like pending nodes.
//
// Images belong to the node or annotation they were attached to, and are stored
// with it as data URLs. The API reports them as references local to their owner,
// which the client resolves by asking for the image's content: either the image
// itself or a preview of it, both immutable and so cacheable for good.
//
// Ephemeral nodes belong to a chat but not to its tree: the system message and
// response a command like /title or /illustrate drives, and the nodes its tool
// steps produce. They exist only while their generation runs, are never saved,
// and are removed from the chat when the generation ends.
//
// Chat metadata includes a title, the model selected for the chat, and the
// selections that resolve the path shown to the user: for each node whose
// displayed child has been chosen, its ID maps to the ID of that child.
// Selections are remembered for nodes off the visible path as well, so that
// navigating back to a branch shows what it showed before. Appending a node
// under a node on the visible path selects it; deleting a node forgets the
// selections that named it. Where nothing is selected, paths continue down a
// node's first child.
//
// Chats transfer in and out in a JSON exchange format: the whole chat with its
// images as data URLs and no pending or ephemeral content, the format the JSON
// files earlier versions saved were written in.
package chat

import (
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"time"

	"uuid"
)

// Type is the type of a content node.
type Type string

const (
	// TypePersona is the persona selected when starting the chat. It is always
	// the root node of the content tree and can't appear anywhere else in the
	// tree.
	TypePersona Type = "persona"
	// TypeUser is a message produced by the user.
	TypeUser Type = "user"
	// TypeAssistant is a message produced by the LLM.
	TypeAssistant Type = "assistant"
	// TypeTool is the result of a tool call made by the LLM: an image the
	// create-image tool generated, with the tool's output text sent back to the
	// LLM as its content.
	TypeTool Type = "tool"
	// TypeSystem is an instruction from the CozyChat system, sent to the LLM as
	// a user message whose content begins with "SYSTEM:". System messages are
	// never shown to the user: the ones a command generation drives are
	// ephemeral nodes outside the tree, though chats saved by earlier versions
	// still carry system messages in theirs.
	TypeSystem Type = "system"
)

// Model is a model identified by its ID, with a flag saying whether the
// reasoning of earlier assistant messages is sent back to it on later turns.
// The JSON form is always an object with id and preserveReasoning; when
// reading, a plain string is also accepted, and is read as having
// preserveReasoning set to false. A missing preserveReasoning in an object
// is likewise read as false.
type Model struct {
	ID                string `json:"id"`
	PreserveReasoning bool   `json:"preserveReasoning"`
}

// UnmarshalJSON accepts either a string, or an object with id and an
// optional preserveReasoning.
func (m *Model) UnmarshalJSON(data []byte) error {
	if string(data) == "null" {
		*m = Model{}
		return nil
	}
	var id string
	if err := json.Unmarshal(data, &id); err == nil {
		m.ID = id
		m.PreserveReasoning = false
		return nil
	}
	var raw struct {
		ID                *string `json:"id"`
		PreserveReasoning *bool   `json:"preserveReasoning"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.ID == nil {
		return fmt.Errorf("model: id is required")
	}
	m.ID = *raw.ID
	if raw.PreserveReasoning != nil {
		m.PreserveReasoning = *raw.PreserveReasoning
	}
	return nil
}

func cloneModel(m *Model) *Model {
	if m == nil {
		return nil
	}
	clone := *m
	return &clone
}

func modelID(m *Model) string {
	if m == nil {
		return ""
	}
	return m.ID
}

func imageModelRef(id string) *Model {
	if id == "" {
		return nil
	}
	return &Model{ID: id}
}

func modelPreserve(m *Model) bool {
	return m != nil && m.PreserveReasoning
}

func boolToInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// ToolCall is a tool call requested by the LLM in an assistant message.
type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// Node is a content node in a chat's content tree. Nodes are immutable: content
// is set on creation, or on completion of a pending node.
type Node struct {
	ID       uuid.UUID  `json:"id"`
	Type     Type       `json:"type"`
	Content  string     `json:"content"`
	Thinking string     `json:"thinking,omitempty"`
	Parent   *uuid.UUID `json:"parent,omitzero"`

	// Model is the model that generated an assistant node, or the image
	// model of a tool node. It is nil while none was selected for the
	// generation. PreserveReasoning is meaningful only for assistant
	// nodes, and is false for tool nodes.
	Model *Model `json:"model,omitempty"`

	// Images are the data URLs of images attached to a user node, sent to the
	// LLM alongside its content, or the data URL of the image a tool node
	// generated.
	Images []string `json:"images,omitempty"`

	// ToolCalls are the tool calls an assistant node requested, in the order
	// the LLM made them.
	ToolCalls []ToolCall `json:"toolCalls,omitempty"`

	// ToolCallID and ToolName identify the tool call a tool node carries out.
	ToolCallID string `json:"toolCallID,omitempty"`
	ToolName   string `json:"toolName,omitempty"`

	// Pending reports whether an assistant or tool node is still streaming or
	// generating. Pending nodes exist only in memory: the API reports them, but
	// they are never saved to disk.
	Pending bool `json:"pending,omitempty"`

	// Ephemeral reports whether a node belongs to the chat but not to its
	// content tree: it is never indexed as a child, so the visible path never
	// reaches it, and it is never saved to disk. Ephemeral nodes live only
	// while the generation that produced them runs.
	Ephemeral bool `json:"ephemeral,omitempty"`
}

// snapshot returns a copy of the node, safe to read without holding the service
// lock.
func (n *Node) snapshot() *Node {
	snapshot := *n
	return &snapshot
}

// imageRef is the reference the API reports in place of the image at index in a
// node or annotation. Refs are local to their owner, which is immutable once
// created and identified by a UUID that is never reused, so a ref keeps naming
// the same image for as long as its owner exists.
func imageRef(index int) string { return "ref:" + strconv.Itoa(index) }

// imageRefs returns the references for all of a node's or annotation's images.
func imageRefs(count int) []string {
	refs := make([]string, count)
	for i := range refs {
		refs[i] = imageRef(i)
	}
	return refs
}

// WithImageRefs returns a copy of the node as the API reports it: its images are
// references the client resolves through the image endpoint, rather than the
// images themselves.
func (n *Node) WithImageRefs() *Node {
	withRefs := n.snapshot()
	withRefs.Images = imageRefs(len(n.Images))
	return withRefs
}

// AnnotationType is the type of an annotation.
type AnnotationType string

const (
	// AnnotationTypeImage is an annotation holding the data URL of an image
	// generated for the chat, such as the illustration of an /illustrate command.
	AnnotationTypeImage AnnotationType = "image"
)

// Annotation is content attached to a node, stored alongside the content tree
// rather than in it: each annotation holds the ID of the node it is attached
// to, like a node holds the ID of its parent. Like nodes, annotations are
// immutable once created, or on completion of a pending annotation.
type Annotation struct {
	ID     uuid.UUID      `json:"id"`
	Type   AnnotationType `json:"type"`
	NodeID uuid.UUID      `json:"nodeId"`

	// Content is the data URL of the image an image annotation holds.
	Content string `json:"content"`

	// Pending reports whether an annotation's content is yet to be generated.
	// Like pending nodes, pending annotations exist only in memory: the API
	// reports them, but they are never saved to disk.
	Pending bool `json:"pending,omitempty"`
}

// snapshot returns a copy of the annotation, safe to read without holding the
// service lock.
func (a *Annotation) snapshot() *Annotation {
	snapshot := *a
	return &snapshot
}

// withImageRefs returns a copy of the annotation as the API reports it: its
// image is a reference the client resolves through the image endpoint, rather
// than the image itself.
func (a *Annotation) withImageRefs() *Annotation {
	withRefs := a.snapshot()
	if a.Content != "" {
		withRefs.Content = imageRef(0)
	}
	return withRefs
}

// Metadata is a chat's mutable metadata.
type Metadata struct {
	// Title is the chat's title as presented to the user, empty until one is
	// generated from the conversation.
	Title string `json:"title"`
	// Model is the model selected for the chat: the initial selection of the
	// model selector when the chat is loaded, nil until one is selected. A
	// non-nil Model with an empty ID records a preserve-reasoning
	// preference for a chat that has no model selected.
	Model *Model `json:"model,omitempty"`
	// ImageModel is the image model selected for the chat: the initial
	// selection of the image model selector when the chat is loaded, empty
	// until one is selected.
	ImageModel string `json:"imageModel,omitempty"`
	// SelectedChildren maps the ID of each node whose displayed child has been
	// chosen to the ID of that child. Selections are kept for nodes off the
	// visible path too, so that navigating back to a branch shows what it showed
	// before.
	SelectedChildren map[uuid.UUID]uuid.UUID `json:"selectedChildren"`
	Updated          time.Time               `json:"updated"`
}

// Chat is a chat session: a content tree along with mutable metadata.
type Chat struct {
	ID       uuid.UUID `json:"id"`
	Metadata Metadata  `json:"metadata"`
	Nodes    []*Node   `json:"nodes"`

	// Annotations are the annotations attached to the chat's nodes, in creation
	// order. Pending annotations are included, like pending nodes: only storage
	// excludes them.
	Annotations []*Annotation `json:"annotations"`

	// Error reports the error that ended a generation for this chat, empty once
	// a generation completes without one. Like pending nodes, it exists only in
	// memory: the API reports it, but it is never saved to disk.
	Error string `json:"error,omitzero"`

	children map[uuid.UUID][]uuid.UUID
	root     *Node
}

type chatDTO Chat

// MarshalJSON reports the chat for the API, with the images of its nodes and
// annotations as references rather than as the images themselves.
func (c *Chat) MarshalJSON() ([]byte, error) {
	return json.Marshal(c.withImageRefs().dto())
}

// snapshot returns a deep copy of the chat, safe to read without holding the
// service lock.
func (c *Chat) snapshot() *Chat {
	out := &Chat{ID: c.ID, Metadata: c.Metadata, Error: c.Error}
	out.Metadata.SelectedChildren = maps.Clone(c.Metadata.SelectedChildren)
	out.Nodes = make([]*Node, 0, len(c.Nodes))
	for _, n := range c.Nodes {
		out.Nodes = append(out.Nodes, n.snapshot())
	}
	out.Annotations = make([]*Annotation, 0, len(c.Annotations))
	for _, a := range c.Annotations {
		out.Annotations = append(out.Annotations, a.snapshot())
	}
	out.rebuild()
	return out
}

// withImageRefs returns a copy of the chat as the API reports it.
func (c *Chat) withImageRefs() *Chat {
	withRefs := c.snapshot()
	for i, n := range withRefs.Nodes {
		withRefs.Nodes[i] = n.WithImageRefs()
	}
	for i, a := range withRefs.Annotations {
		withRefs.Annotations[i] = a.withImageRefs()
	}
	return withRefs
}

// dto returns the chat for JSON serialization. Pending and ephemeral nodes are
// included: the API reports them, and only storage excludes them.
func (c *Chat) dto() *chatDTO {
	dto := chatDTO{ID: c.ID, Metadata: c.Metadata, Error: c.Error, Nodes: c.Nodes, Annotations: c.Annotations}
	if dto.Metadata.SelectedChildren == nil {
		dto.Metadata.SelectedChildren = map[uuid.UUID]uuid.UUID{}
	}
	if dto.Annotations == nil {
		dto.Annotations = []*Annotation{}
	}
	return &dto
}

func (c *Chat) UnmarshalJSON(data []byte) error {
	var dto chatDTO
	if err := json.Unmarshal(data, &dto); err != nil {
		return err
	}
	*c = Chat(dto)
	c.rebuild()
	return nil
}

// exportData returns a chat in the JSON exchange format: the whole chat with
// its images as data URLs, without pending or ephemeral nodes and annotations,
// and without the generation error. It is the format the export endpoint
// serves and the import endpoint accepts, and the one the JSON files earlier
// versions saved were written in.
func exportData(chat *Chat) ([]byte, error) {
	dto := chat.dto()
	dto.Error = ""
	dto.Nodes = make([]*Node, 0, len(dto.Nodes))
	for _, n := range chat.Nodes {
		if !n.Pending && !n.Ephemeral {
			dto.Nodes = append(dto.Nodes, n)
		}
	}
	dto.Annotations = make([]*Annotation, 0, len(dto.Annotations))
	for _, a := range chat.Annotations {
		if !a.Pending {
			dto.Annotations = append(dto.Annotations, a)
		}
	}
	return json.Marshal(dto)
}

func newChat(id uuid.UUID, title string) *Chat {
	return &Chat{
		ID:          id,
		Metadata:    Metadata{Title: title, SelectedChildren: map[uuid.UUID]uuid.UUID{}, Updated: time.Now().UTC()},
		Nodes:       []*Node{},
		Annotations: []*Annotation{},
		children:    map[uuid.UUID][]uuid.UUID{},
	}
}

// rebuild recomputes the in-memory root and child index from the node list.
func (c *Chat) rebuild() {
	c.root = nil
	c.children = map[uuid.UUID][]uuid.UUID{}
	for _, n := range c.Nodes {
		if n.Parent == nil {
			c.root = n
			continue
		}
		if n.Ephemeral {
			// Ephemeral nodes are out of the tree: indexing them would put
			// them on the visible path.
			continue
		}
		c.children[*n.Parent] = append(c.children[*n.Parent], n.ID)
	}
}

// Root returns the root node of the content tree, which is always the persona
// node.
func (c *Chat) Root() *Node { return c.root }

// Node returns the node with the given ID, or nil.
func (c *Chat) Node(id uuid.UUID) *Node {
	for _, n := range c.Nodes {
		if n.ID == id {
			return n
		}
	}
	return nil
}

// Children returns the children of a node in creation order.
func (c *Chat) Children(id uuid.UUID) []*Node {
	var kids []*Node
	for _, childID := range c.children[id] {
		kids = append(kids, c.Node(childID))
	}
	return kids
}

// VisiblePath returns the nodes along the visible path, starting at the root
// persona node.
func (c *Chat) VisiblePath() []*Node {
	var path []*Node
	for node := c.root; node != nil; node = c.visibleChild(node) {
		path = append(path, node)
	}
	return path
}

// displayPath returns the nodes along the visible path that the user is shown:
// system messages are not shown, and neither is anything after them on the path.
func (c *Chat) displayPath() []*Node {
	path := c.VisiblePath()
	for i, n := range path {
		if n.Type == TypeSystem {
			return path[:i]
		}
	}
	return path
}

// ancestry returns the nodes from the root down to node, inclusive, following
// parent links, whatever branch of the tree they are on.
func ancestry(c *Chat, node *Node) []*Node {
	var path []*Node
	for node != nil {
		path = append(path, node)
		if node.Parent == nil {
			break
		}
		node = c.Node(*node.Parent)
	}
	slices.Reverse(path)
	return path
}

// visibleChild returns the child of node on the visible path, or nil if it has
// none. A node with exactly one child is followed automatically; otherwise the
// recorded selection decides, defaulting to the first child.
func (c *Chat) visibleChild(node *Node) *Node {
	kids := c.Children(node.ID)
	if len(kids) == 0 {
		return nil
	}
	if len(kids) > 1 {
		if selected := c.Metadata.SelectedChildren[node.ID]; selected != (uuid.UUID{}) {
			for _, kid := range kids {
				if kid.ID == selected {
					return kid
				}
			}
		}
	}
	return kids[0]
}

// appendNode appends node as a child of parent (nil for the root node),
// selecting it as the displayed child if parent is on the visible path. An
// ephemeral node joins the chat's node list without becoming part of its tree:
// it is not indexed as a child, selected, or shown on the visible path.
func (c *Chat) appendNode(parent, node *Node) {
	if parent != nil {
		node.Parent = &parent.ID
	}

	c.Nodes = append(c.Nodes, node)
	if parent == nil {
		c.root = node
		c.touch()
		return
	}
	if node.Ephemeral {
		c.touch()
		return
	}

	c.children[parent.ID] = append(c.children[parent.ID], node.ID)
	if len(c.children[parent.ID]) > 1 && indexOfNodeOnPath(c, parent) >= 0 {
		c.selectChild(parent.ID, node.ID)
	}
	c.touch()
}

// selectChild records child as the displayed child of parent.
func (c *Chat) selectChild(parent, child uuid.UUID) {
	if c.Metadata.SelectedChildren == nil {
		c.Metadata.SelectedChildren = map[uuid.UUID]uuid.UUID{}
	}
	c.Metadata.SelectedChildren[parent] = child
}

// useModel records model as the model that generates node and as the model
// selected for the chat, defaulting to the chat's current selection when none
// was given, or when the given model has no ID. A given model replaces the
// chat's selection, including its preserve-reasoning preference.
func (c *Chat) useModel(node *Node, model *Model) {
	if model == nil || model.ID == "" {
		model = c.Metadata.Model
	}
	node.Model = cloneModel(model)
	c.Metadata.Model = cloneModel(model)
}

// deleteNode removes node and its children from the tree, forgetting the
// selections that named any of them. Ephemeral exchanges hanging off the node
// go with it: the walk follows the node list rather than the child index,
// which leaves ephemeral nodes out.
func (c *Chat) deleteNode(node *Node) error {
	if node == c.root {
		return fmt.Errorf("cannot delete the root node")
	}

	removed := map[uuid.UUID]bool{node.ID: true}
	stack := []uuid.UUID{node.ID}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		for _, n := range c.Nodes {
			if n.Parent != nil && *n.Parent == id && !removed[n.ID] {
				removed[n.ID] = true
				stack = append(stack, n.ID)
			}
		}
	}

	var kept []*Node
	for _, n := range c.Nodes {
		if !removed[n.ID] {
			kept = append(kept, n)
		}
	}
	c.Nodes = kept

	var keptAnnotations []*Annotation
	for _, a := range c.Annotations {
		if !removed[a.NodeID] {
			keptAnnotations = append(keptAnnotations, a)
		}
	}
	c.Annotations = keptAnnotations

	c.rebuild()
	for id, child := range c.Metadata.SelectedChildren {
		if removed[id] || removed[child] {
			delete(c.Metadata.SelectedChildren, id)
		}
	}
	c.touch()
	return nil
}

// deleteAnnotation removes the annotation with the given ID, reporting whether
// it was there.
func (c *Chat) deleteAnnotation(id uuid.UUID) bool {
	kept := make([]*Annotation, 0, len(c.Annotations))
	removed := false
	for _, a := range c.Annotations {
		if a.ID == id {
			removed = true
			continue
		}
		kept = append(kept, a)
	}
	if removed {
		c.Annotations = kept
		c.touch()
	}
	return removed
}

// indexOfNodeOnPath returns the index of node on the visible path, or -1.
func indexOfNodeOnPath(c *Chat, node *Node) int {
	if node == nil {
		return -1
	}
	for i, n := range c.VisiblePath() {
		if n.ID == node.ID {
			return i
		}
	}
	return -1
}

func (c *Chat) touch() {
	c.Metadata.Updated = time.Now().UTC()
}
