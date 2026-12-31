// Package chat services chats: it owns the in-memory set of chats, persists
// them to a SQLite database on every change, and drives LLM completions for
// pending assistant responses and the tool calls they make, including image
// generation and reading skills.
//
// Streaming state is maintained on the service: generation runs in the
// background, independent of any client connection, and subscribers are
// notified as message content streams in. Pending responses exist only in
// memory and are saved only on completion, which a stopped generation reaches
// with the content streamed so far. Chats and nodes handed to callers are
// snapshots, safe to read without holding the service lock.
//
// The generations a command like /title or /illustrate drives keep its system
// message and responses out of the chat tree: they are ephemeral nodes,
// removed from the chat when the generation ends.
//
// Chat data lives in the SQLite database at the path the service is created
// with; persona files in $XDG_DATA_HOME/cozychat/personas are read through the
// persona package, and skills in $XDG_DATA_HOME/cozychat/skills through the
// skill package.
package chat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"

	"uuid"

	"ianjohnson.dev/cozychat/internal/config"
	"ianjohnson.dev/cozychat/internal/persona"
	"ianjohnson.dev/cozychat/internal/provider"
	"ianjohnson.dev/cozychat/internal/skill"
)

// Service owns the set of chats, their persistence, and LLM communication.
type Service struct {
	cfg         *config.Config
	store       *Store
	personaDir  string
	provider    *provider.Provider
	skills      []*skill.Skill
	skillByName map[string]*skill.Skill

	mu          sync.Mutex
	chats       map[string]*Chat
	subscribers map[uuid.UUID]map[chan struct{}]struct{}
	// generations holds the in-flight generations, keyed by the pending node
	// each one is filling.
	generations map[uuid.UUID]*generation

	ctx    context.Context
	cancel context.CancelFunc
}

// Errors reported by the service for chats that are not in it, or are already.
var (
	// ErrChatNotFound is reported when a chat is not in the service.
	ErrChatNotFound = errors.New("chat not found")
	// ErrChatExists is reported when a chat with the same ID is already in the
	// service.
	ErrChatExists = errors.New("chat already exists")
)

// Summary is a chat as returned by the chat listing endpoint.
type Summary struct {
	ID      uuid.UUID `json:"id"`
	Title   string    `json:"title"`
	Updated time.Time `json:"updated"`
}

// NewService creates a service backed by the SQLite database at dbPath, the
// personas directory, and the skills directory, loading existing chats from
// the database and scanning the skills directory for available skills. The
// database and its directory are created if needed; EnsureDefaultPersonas
// should be called separately for the personas directory. Skills are scanned
// only here: skills added afterwards are not seen until the server restarts.
func NewService(ctx context.Context, cfg *config.Config, dbPath, personaDir, skillsDir string) (*Service, error) {
	store, err := OpenStore(dbPath)
	if err != nil {
		return nil, err
	}
	chats, err := store.LoadChats()
	if err != nil {
		store.Close()
		return nil, err
	}
	skills, err := skill.Load(skillsDir)
	if err != nil {
		store.Close()
		return nil, err
	}
	skillByName := make(map[string]*skill.Skill, len(skills))
	for _, s := range skills {
		skillByName[s.Name] = s
	}

	ctx, cancel := context.WithCancel(ctx)
	return &Service{
		cfg:         cfg,
		store:       store,
		personaDir:  personaDir,
		provider:    provider.New(cfg.Provider),
		skills:      skills,
		skillByName: skillByName,
		chats:       chats,
		subscribers: map[uuid.UUID]map[chan struct{}]struct{}{},
		generations: map[uuid.UUID]*generation{},
		ctx:         ctx,
		cancel:      cancel,
	}, nil
}

// Shutdown cancels any in-flight generations and closes the database.
func (s *Service) Shutdown() {
	s.cancel()
	s.store.Close()
}

// ListChats returns summaries of all chats, most recently updated first.
func (s *Service) ListChats() []Summary {
	s.mu.Lock()
	defer s.mu.Unlock()

	var summaries []Summary
	for _, chat := range s.chats {
		summaries = append(summaries, Summary{
			ID:      chat.ID,
			Title:   chat.Metadata.Title,
			Updated: chat.Metadata.Updated,
		})
	}
	sort.Slice(summaries, func(i, j int) bool { return summaries[i].Updated.After(summaries[j].Updated) })
	return summaries
}

// GetChat returns a snapshot copy of the chat with the given ID, safe to read
// without holding the service lock, or nil if not found.
func (s *Service) GetChat(id uuid.UUID) *Chat {
	s.mu.Lock()
	defer s.mu.Unlock()
	chat := s.chats[id.String()]
	if chat == nil {
		return nil
	}
	return chat.snapshot()
}

// GetNode returns a snapshot copy of a node, safe to read without holding the
// service lock, or nil if the chat or node was not found.
func (s *Service) GetNode(chatID, nodeID uuid.UUID) *Node {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, node := s.lookup(chatID, nodeID)
	if node == nil {
		return nil
	}
	return node.snapshot()
}

// GetImage returns the content of one of a chat's images, as the image endpoint
// serves it. owner is the ID of the node or annotation holding the image, and
// ref the ID of the image within it, which is the one its data is reported
// under. preview asks for a smaller preview of the image rather than for the
// image itself. It returns nil when the chat, the owner, or the image is not
// found.
func (s *Service) GetImage(chatID, owner uuid.UUID, ref int, preview bool) (*Image, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, nil
	}

	var dataURL string
	if node := chat.Node(owner); node != nil {
		if ref < 0 || ref >= len(node.Images) {
			return nil, nil
		}
		dataURL = node.Images[ref]
	} else {
		// An annotation holds a single image, reported as ref:0.
		var annotation *Annotation
		for _, a := range chat.Annotations {
			if a.ID == owner {
				annotation = a
				break
			}
		}
		if annotation == nil || ref != 0 {
			return nil, nil
		}
		dataURL = annotation.Content
	}
	if dataURL == "" {
		return nil, nil
	}

	image, err := imageData(dataURL, preview)
	if err != nil {
		return nil, fmt.Errorf("image ref:%d of %s: %w", ref, owner, err)
	}
	return image, nil
}

// CreateChat starts a new chat with the given persona and no title, so that one
// can be generated from the conversation.
func (s *Service) CreateChat(personaID string) (*Chat, error) {
	p, err := persona.Get(s.personaDir, personaID)
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, fmt.Errorf("persona %q not found", personaID)
	}
	return s.createChatWithDefinition(p.Definition)
}

// CreateChatWithDefinition starts a new chat with the given persona definition
// and no title, so that one can be generated from the conversation. Unlike
// CreateChat, the definition is used as given rather than loaded from a persona
// file.
func (s *Service) CreateChatWithDefinition(definition string) (*Chat, error) {
	if strings.TrimSpace(definition) == "" {
		return nil, fmt.Errorf("persona definition is empty")
	}
	return s.createChatWithDefinition(definition)
}

func (s *Service) createChatWithDefinition(definition string) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := newChat(uuid.New(), "")
	chat.appendNode(nil, &Node{ID: uuid.New(), Type: TypePersona, Content: definition})
	if s.cfg.Provider.DefaultModel != nil {
		chat.Metadata.Model = &Model{ID: s.cfg.Provider.DefaultModel.ID, PreserveReasoning: s.cfg.Provider.DefaultModel.PreserveReasoning}
	} else {
		// With no default model, preserve reasoning by default.
		chat.Metadata.Model = &Model{PreserveReasoning: true}
	}
	chat.Metadata.ImageModel = s.cfg.Provider.DefaultImageModel
	if err := s.store.SaveChat(chat); err != nil {
		return nil, err
	}
	s.chats[chat.ID.String()] = chat
	return chat.snapshot(), nil
}

// DeleteChat removes a chat from the service and from the database, cancelling
// any generation in flight for it.
func (s *Service) DeleteChat(id uuid.UUID) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[id.String()]
	if chat == nil {
		return ErrChatNotFound
	}
	delete(s.chats, id.String())

	for _, node := range chat.Nodes {
		if gen, ok := s.generations[node.ID]; ok {
			delete(s.generations, node.ID)
			gen.cancel()
		}
	}

	return s.store.DeleteChat(id)
}

// ExportChat returns a chat in the JSON exchange format, with its images as
// data URLs and no pending or ephemeral content.
func (s *Service) ExportChat(id uuid.UUID) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[id.String()]
	if chat == nil {
		return nil, ErrChatNotFound
	}
	return exportData(chat)
}

// ImportChat imports a chat in the JSON exchange format, keeping its ID, and
// returns the imported chat. It fails if a chat with that ID is already in the
// service.
func (s *Service) ImportChat(data []byte) (*Chat, error) {
	chat := &Chat{}
	if err := json.Unmarshal(data, chat); err != nil {
		return nil, fmt.Errorf("parse chat: %w", err)
	}
	if chat.ID == uuid.Nil() {
		return nil, fmt.Errorf("chat has no ID")
	}
	if chat.Root() == nil {
		return nil, fmt.Errorf("chat has no root node")
	}
	// The exchange format carries no pending or ephemeral content; flags in an
	// imported file are cleared so nothing is left behind in memory only.
	for _, node := range chat.Nodes {
		node.Pending = false
		node.Ephemeral = false
	}
	for _, annotation := range chat.Annotations {
		annotation.Pending = false
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.chats[chat.ID.String()]; ok {
		return nil, ErrChatExists
	}
	if err := s.store.InsertChat(chat); err != nil {
		return nil, err
	}
	s.chats[chat.ID.String()] = chat
	return chat.snapshot(), nil
}

// AppendNode appends a new node of the given type as a child of parent, starting
// an LLM completion if the node is an assistant message. model is the model
// selected for the generation of an assistant node; a nil or ID-less one leaves
// the chat's current selection in place. It returns the created node, or nil if
// the chat or parent was not found.
func (s *Service) AppendNode(chatID, parentID uuid.UUID, nodeType Type, content string, model *Model) *Node {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat, node := s.lookup(chatID, parentID)
	if chat == nil || node == nil {
		return nil
	}
	if nodeType == TypePersona {
		return nil
	}

	child := &Node{ID: uuid.New(), Type: nodeType, Content: content}
	if nodeType == TypeAssistant {
		chat.useModel(child, model)
	}
	chat.appendNode(node, child)
	s.save(chat)

	if nodeType == TypeAssistant {
		s.startGeneration(chat, child, nil)
	}
	return child.snapshot()
}

// Respond appends a user message responding to the given node, starts an LLM
// completion for it, and returns the saved user message and the ID of the
// pending assistant response. images are the data URLs attached to the user
// message, and model is the model selected for the response; a nil or ID-less
// model leaves the chat's current selection in place. It fails if the node to respond
// to is itself a pending response, as user messages must not be children of
// user messages and an incomplete response is not yet something to respond to.
func (s *Service) Respond(chatID, respondToID uuid.UUID, content string, images []string, model *Model) (node *Node, responseID uuid.UUID, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat, respondTo := s.lookup(chatID, respondToID)
	if chat == nil || respondTo == nil {
		return nil, uuid.Nil(), fmt.Errorf("chat or message not found")
	}
	if respondTo.Pending {
		return nil, uuid.Nil(), fmt.Errorf("cannot respond to a pending message")
	}

	user := &Node{ID: uuid.New(), Type: TypeUser, Content: content, Images: images}
	chat.appendNode(respondTo, user)

	response := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true}
	chat.useModel(response, model)
	chat.appendNode(user, response)
	s.save(chat)

	s.startGeneration(chat, response, nil)
	return user.snapshot(), response.ID, nil
}

// StopGeneration finalizes a pending assistant response or tool node
// immediately, keeping the content or image generated so far, and returns the
// completed node. The generation is cancelled; whatever it does after the stop
// is discarded.
func (s *Service) StopGeneration(chatID, nodeID uuid.UUID) (*Node, error) {
	s.mu.Lock()
	chat, node := s.lookup(chatID, nodeID)
	if chat == nil || node == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("chat or message not found")
	}
	if node.Type != TypeAssistant && node.Type != TypeTool {
		s.mu.Unlock()
		return nil, fmt.Errorf("only assistant or tool messages can be stopped")
	}
	if !node.Pending {
		s.mu.Unlock()
		return nil, fmt.Errorf("message is not streaming")
	}

	node.Pending = false
	s.save(chat)
	gen := s.generations[node.ID]
	s.mu.Unlock()

	if gen != nil {
		gen.cancel()
	}
	s.notify(node.ID)
	return node.snapshot(), nil
}

// Regenerate starts a fork where the assistant responds again to a message, and
// returns the pending response node. model is the model selected for the
// response; a nil or ID-less one leaves the chat's current selection in place.
// Regenerating a user message appends the response as a child of it;
// regenerating an assistant message appends it beside that message, as both are
// responses to the same message.
func (s *Service) Regenerate(chatID, messageID uuid.UUID, model *Model) (*Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat, message := s.lookup(chatID, messageID)
	if chat == nil || message == nil {
		return nil, fmt.Errorf("chat or message not found")
	}
	if message.Pending {
		return nil, fmt.Errorf("message is still streaming")
	}

	respondTo := message
	if message.Type == TypeAssistant && message.Parent != nil {
		respondTo = chat.Node(*message.Parent)
	}
	if respondTo == nil {
		return nil, fmt.Errorf("chat or message not found")
	}

	response := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true}
	chat.useModel(response, model)
	chat.appendNode(respondTo, response)
	s.save(chat)

	s.startGeneration(chat, response, nil)
	return response.snapshot(), nil
}

// DeleteNode deletes a node and its children from the content tree, returning
// the updated chat.
func (s *Service) DeleteNode(chatID, nodeID uuid.UUID) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat, node := s.lookup(chatID, nodeID)
	if chat == nil || node == nil {
		return nil, fmt.Errorf("chat or node not found")
	}
	if err := chat.deleteNode(node); err != nil {
		return nil, err
	}
	s.save(chat)
	return chat.snapshot(), nil
}

// DeleteAnnotation removes an annotation from a chat, returning the updated
// chat. Deleting a pending annotation drops it for good: the generation behind
// it completes into the annotation it no longer belongs to.
func (s *Service) DeleteAnnotation(chatID, annotationID uuid.UUID) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}
	if !chat.deleteAnnotation(annotationID) {
		return nil, fmt.Errorf("annotation not found")
	}
	s.save(chat)
	return chat.snapshot(), nil
}

// SelectChild records child as the displayed child of parent and returns the
// updated chat.
func (s *Service) SelectChild(chatID, parentID, childID uuid.UUID) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}
	parent, child := chat.Node(parentID), chat.Node(childID)
	if parent == nil || child == nil {
		return nil, fmt.Errorf("chat or nodes not found")
	}
	if child.Parent == nil || *child.Parent != parentID {
		return nil, fmt.Errorf("node %s is not a child of %s", childID, parentID)
	}

	chat.selectChild(parentID, childID)
	s.save(chat)
	return chat.snapshot(), nil
}

// SetModel records model as the model selected for a chat and returns the
// updated chat.
func (s *Service) SetModel(chatID uuid.UUID, model *Model) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}
	if model != nil {
		chat.Metadata.Model = cloneModel(model)
	}
	s.save(chat)
	return chat.snapshot(), nil
}

// SetPreserveReasoning records whether a chat preserves reasoning and
// returns the updated chat, leaving its model ID unchanged.
func (s *Service) SetPreserveReasoning(chatID uuid.UUID, preserve bool) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}
	chat.Metadata.Model = &Model{ID: modelID(chat.Metadata.Model), PreserveReasoning: preserve}
	s.save(chat)
	return chat.snapshot(), nil
}

// SetImageModel records the image model selected for a chat and returns the
// updated chat.
func (s *Service) SetImageModel(chatID uuid.UUID, model string) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}
	chat.Metadata.ImageModel = model
	s.save(chat)
	return chat.snapshot(), nil
}

// SetTitle records a new title for a chat and returns the updated chat. An empty
// title leaves the chat untitled, so that a title can be generated from the
// conversation.
func (s *Service) SetTitle(chatID uuid.UUID, title string) (*Chat, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}
	chat.Metadata.Title = title
	s.save(chat)
	return chat.snapshot(), nil
}

// generation is the state of an in-flight generation. For the generations a
// command like /title or /illustrate drives, it carries the annotation the
// generation completes and the ephemeral nodes it owns: the system message and
// response it was started with, and any tool node or follow-up response a tool
// step produces. Ephemeral nodes stream, stop, and finalize like pending tree
// nodes, but they are out of the chat tree and are removed from the chat when
// the generation ends.
type generation struct {
	cancel     context.CancelFunc
	annotation *Annotation
	ephemeral  []*Node
}

// useImage records imageURL on the generation's annotation, completing it if
// it is still pending, or appending a new annotation for the image if not.
// s.mu must be held.
func (gen *generation) useImage(chat *Chat, imageURL string) {
	if gen.annotation.Pending {
		gen.annotation.Content = imageURL
		gen.annotation.Pending = false
		return
	}
	chat.Annotations = append(chat.Annotations, &Annotation{
		ID:      uuid.New(),
		Type:    AnnotationTypeImage,
		NodeID:  gen.annotation.NodeID,
		Content: imageURL,
	})
}

// Illustrate has the LLM illustrate the chat: it starts a generation whose
// ephemeral system message, asking for one on top of the last displayed
// message, requires the create-image tool, and attaches a pending image
// annotation to that message for the generated image. Like pending responses,
// the pending annotation exists only in memory until the image is generated.
// It fails unless the chat ends with a completed assistant message for the
// system message to respond to.
func (s *Service) Illustrate(chatID uuid.UUID, guidance string) (*Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}

	path := chat.displayPath()
	if len(path) == 0 {
		return nil, fmt.Errorf("chat has no messages")
	}
	target := path[len(path)-1]
	if target.Type != TypeAssistant || target.Pending {
		return nil, fmt.Errorf("the chat must end with an assistant message")
	}
	return s.illustrate(chat, target, guidance)
}

// IllustrateNode is like Illustrate, but illustrates the chat up to the given
// node instead of the last displayed message, so the ephemeral branch starts
// there. It fails unless the node is a completed assistant message.
func (s *Service) IllustrateNode(chatID, nodeID uuid.UUID, guidance string) (*Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat, target := s.lookup(chatID, nodeID)
	if chat == nil || target == nil {
		return nil, fmt.Errorf("chat or message not found")
	}
	if target.Type != TypeAssistant || target.Pending {
		return nil, fmt.Errorf("the message to illustrate from is not a completed assistant message")
	}
	return s.illustrate(chat, target, guidance)
}

// illustrate starts an illustration generation on top of target. s.mu must be
// held, and target must be a completed assistant message.
func (s *Service) illustrate(chat *Chat, target *Node, guidance string) (*Node, error) {
	system := &Node{ID: uuid.New(), Type: TypeSystem, Content: illustrationInstruction(guidance), Ephemeral: true}
	chat.appendNode(target, system)

	annotation := &Annotation{ID: uuid.New(), Type: AnnotationTypeImage, NodeID: target.ID, Pending: true}
	chat.Annotations = append(chat.Annotations, annotation)

	response := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true, Model: cloneModel(chat.Metadata.Model), Ephemeral: true}
	chat.appendNode(system, response)
	s.save(chat)

	s.startGeneration(chat, response, &generation{annotation: annotation, ephemeral: []*Node{system, response}})
	return response.snapshot(), nil
}

// GenerateTitle has the LLM title a chat, appending a system message asking for
// one on top of the last displayed message, and returns the pending response
// whose content becomes the chat's title. It fails unless the displayed path
// ends in a completed assistant message for the system message to respond to.
func (s *Service) GenerateTitle(chatID uuid.UUID) (*Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, fmt.Errorf("chat not found")
	}

	path := chat.displayPath()
	if len(path) == 0 {
		return nil, fmt.Errorf("chat has no messages")
	}
	last := path[len(path)-1]
	if last.Type != TypeAssistant || last.Pending {
		return nil, fmt.Errorf("the chat must end with an assistant message")
	}
	return s.generateTitle(chat, last).snapshot(), nil
}

// generateTitle starts a generation for a title under respondTo: the system
// message asking for one and the response replying to it are ephemeral nodes
// out of the chat tree, and the response's content becomes the chat's title.
// It returns the pending response node. s.mu must be held.
func (s *Service) generateTitle(chat *Chat, respondTo *Node) *Node {
	system := &Node{ID: uuid.New(), Type: TypeSystem, Content: titleInstruction, Ephemeral: true}
	chat.appendNode(respondTo, system)

	response := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true, Model: cloneModel(chat.Metadata.Model), Ephemeral: true}
	chat.appendNode(system, response)
	s.save(chat)

	s.startGeneration(chat, response, &generation{ephemeral: []*Node{system, response}})
	return response
}

// ListModels returns the models available from the configured API.
func (s *Service) ListModels(ctx context.Context) ([]provider.ModelInfo, error) {
	return s.provider.ListModels(ctx)
}

// Subscribe registers a listener notified whenever the given node changes. The
// returned function must be called to cancel the subscription.
func (s *Service) Subscribe(nodeID uuid.UUID) (func(), <-chan struct{}) {
	ch := make(chan struct{}, 1)

	s.mu.Lock()
	defer s.mu.Unlock()

	subscribers, ok := s.subscribers[nodeID]
	if !ok {
		subscribers = map[chan struct{}]struct{}{}
		s.subscribers[nodeID] = subscribers
	}
	subscribers[ch] = struct{}{}

	return func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		delete(subscribers, ch)
		if len(subscribers) == 0 {
			delete(s.subscribers, nodeID)
		}
	}, ch
}

func (s *Service) lookup(chatID, nodeID uuid.UUID) (*Chat, *Node) {
	chat := s.chats[chatID.String()]
	if chat == nil {
		return nil, nil
	}
	return chat, chat.Node(nodeID)
}

// save persists a chat; s.mu must be held. A chat deleted while a generation
// was in flight is no longer in the set and writes nothing.
func (s *Service) save(chat *Chat) error {
	if _, ok := s.chats[chat.ID.String()]; !ok {
		return nil
	}
	return s.store.SaveChat(chat)
}

// notify signals subscribers of the given node; s.mu must not be held.
func (s *Service) notify(nodeID uuid.UUID) {
	s.mu.Lock()
	subscribers := maps.Clone(s.subscribers[nodeID])
	s.mu.Unlock()

	for ch := range subscribers {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// startGeneration starts a background generation for a pending assistant node,
// filling its content as chunks arrive, carrying out the tool calls its
// completions request, and completing it when a completion ends without any.
// The generation is registered under the pending node and moves to each new
// pending node as the generation advances. gen is nil for a generation driven
// by a message rather than a command: it owns no ephemeral nodes and completes
// no annotation. s.mu must be held.
func (s *Service) startGeneration(chat *Chat, node *Node, gen *generation) {
	ctx, cancel := context.WithCancel(s.ctx)
	if gen == nil {
		gen = &generation{cancel: cancel}
	} else {
		gen.cancel = cancel
	}
	s.generations[node.ID] = gen
	go s.runGeneration(chat, node, gen, ctx)
}

// maxToolSteps is the number of tool steps a single generation carries out:
// once a generation has taken that many, the tool calls a completion requests
// are recorded on its response but not carried out, ending the generation.
const maxToolSteps = 10

// runGeneration drives a generation: it streams an LLM completion into the
// pending node and, whenever the completion ends with create-image tool calls,
// hands them to completeToolStep and streams the next completion into the node
// it returns. The generation ends when a completion ends without tool calls,
// or the generation is stopped, deleted, or shut down. An illustration
// generation ends after its tool step, and its pending annotation is dropped
// if the generation ended without producing its image. When it ends, the
// generation drops its ephemeral nodes from the chat: they have streamed their
// last content, and nothing refers to them but the chat's node list.
func (s *Service) runGeneration(chat *Chat, node *Node, gen *generation, ctx context.Context) {
	defer gen.cancel()
	defer func() { s.forgetGeneration(node.ID) }()
	if gen.annotation != nil {
		defer s.dropPendingAnnotation(chat, gen.annotation)
	}
	if len(gen.ephemeral) > 0 {
		defer s.dropEphemeral(chat, gen)
	}

	for step := 0; ; step++ {
		next := s.streamCompletion(chat, node, gen, ctx, step)
		if next == nil {
			return
		}
		node = next
	}
}

// streamCompletion streams one LLM completion into the pending node. When
// the completion ends with tool calls, it hands them to completeToolStep
// and returns the node the next completion streams into; otherwise it
// finalizes the node and returns nil. step counts the tool steps the
// generation has already taken. Only completions that run to the end
// report their stream errors.
func (s *Service) streamCompletion(chat *Chat, node *Node, gen *generation, ctx context.Context, step int) *Node {
	model, preserveReasoning := s.effectiveModel(node)
	var toolChoice string
	if gen.annotation != nil && step == 0 {
		// The illustration must produce an image: require the tool that makes one.
		toolChoice = createImageTool.Name
	}

	var content, thinking string
	var toolCalls []ToolCall
	var received, stopped bool
	supportsImages := false
	if s.hasToolImage(chat, node) {
		// The next request carries a tool result with an image: send it
		// only when the model can see images.
		var err error
		supportsImages, err = s.provider.ModelSupportsImages(ctx, model)
		if err != nil {
			log.Printf("cozychat: checking whether model %q supports images: %v", model, err)
		}
	}
	err := s.provider.Stream(ctx, model, s.buildMessages(chat, node, supportsImages, preserveReasoning), s.tools(), toolChoice, func(chunk provider.Chunk) bool {
		received = true
		switch chunk.Type {
		case provider.ChunkText:
			content += chunk.Text
		case provider.ChunkReasoning:
			thinking += chunk.Text
		case provider.ChunkToolCall:
			toolCalls = append(toolCalls, ToolCall{
				ID:    chunk.ToolCallID,
				Name:  chunk.ToolName,
				Input: json.RawMessage(chunk.ToolInput),
			})
		default:
			return true
		}
		if !s.fillGeneration(node, content, thinking) {
			stopped = true
			return false
		}
		return true
	})
	if stopped {
		// The generation was stopped mid-stream: treat the stream as
		// cancelled, as a stream error arriving with it would be.
		err = context.Canceled
	}

	if len(toolCalls) > 0 && step < maxToolSteps && !errors.Is(err, context.Canceled) {
		return s.completeToolStep(chat, node, gen, toolCalls, err, ctx)
	}
	if len(toolCalls) > 0 {
		// The generation is out of tool steps or was stopped: record the
		// calls on the response, but carry them out no further.
		s.mu.Lock()
		node.ToolCalls = toolCalls
		s.mu.Unlock()
	}
	if s.finishGeneration(chat, node, content, thinking, err) && err != nil && !errors.Is(err, context.Canceled) {
		if received {
			log.Printf("cozychat: LLM stream ended with error: %v", err)
		} else {
			log.Printf("cozychat: LLM stream: %v", err)
		}
	}
	return nil
}

// completeToolStep finishes a generation step that ended with tool calls: it
// records the calls on the assistant node and appends one pending tool node
// per call, chained under the assistant node so that the visible path stays
// linear and the message order is reconstructable. Finalizing the assistant
// node and appending the tool nodes happen under a single lock hold, so that
// clients reloading after the assistant node completes see the pending tool
// nodes. It then carries out the calls in turn, filling the tool nodes and
// handing each generated image to the generation's annotation, and appends
// the assistant node the next completion streams into, returning it. Nodes of
// an ephemeral generation are ephemeral too, and belong to it: an illustration
// generation ends after its tool step instead. It returns nil when the step
// was stopped or deleted midway through, or for an illustration.
func (s *Service) completeToolStep(chat *Chat, node *Node, gen *generation, toolCalls []ToolCall, err error, ctx context.Context) *Node {
	s.mu.Lock()
	imageModel := s.imageModel(chat)
	if !node.Pending {
		// The assistant node was stopped while its stream was ending.
		s.mu.Unlock()
		return nil
	}
	failed := err != nil && !errors.Is(err, context.Canceled)
	node.Pending = false
	node.ToolCalls = toolCalls
	if failed {
		chat.Error = err.Error()
	} else {
		chat.Error = ""
	}

	var tools []*Node
	parent := node
	for _, call := range toolCalls {
		var model *Model
		if call.Name == createImageTool.Name {
			model = imageModelRef(imageModel)
		}
		tool := &Node{
			ID:         uuid.New(),
			Type:       TypeTool,
			ToolCallID: call.ID,
			ToolName:   call.Name,
			Model:      model,
			Pending:    true,
			Ephemeral:  node.Ephemeral,
		}
		chat.appendNode(parent, tool)
		if node.Ephemeral {
			gen.ephemeral = append(gen.ephemeral, tool)
		}
		tools = append(tools, tool)
		parent = tool
	}
	delete(s.generations, node.ID)
	s.generations[tools[0].ID] = gen
	s.save(chat)
	s.mu.Unlock()

	s.notify(node.ID)

	for i, tool := range tools {
		imageURL, output, toolErr := s.runTool(ctx, imageModel, toolCalls[i])

		s.mu.Lock()
		if !tool.Pending {
			// The tool node was stopped or deleted mid-generation; the
			// generation ends here.
			delete(s.generations, tool.ID)
			s.mu.Unlock()
			return nil
		}
		tool.Content = output
		if imageURL != "" {
			tool.Images = []string{imageURL}
		}
		tool.Pending = false
		if toolErr != nil && !errors.Is(toolErr, context.Canceled) {
			chat.Error = toolErr.Error()
		} else {
			chat.Error = ""
		}
		if gen.annotation != nil && imageURL != "" {
			gen.useImage(chat, imageURL)
		}
		s.save(chat)
		s.mu.Unlock()

		s.notify(tool.ID)

		if errors.Is(toolErr, context.Canceled) {
			delete(s.generations, tool.ID)
			return nil
		}
		if i < len(tools)-1 {
			s.mu.Lock()
			delete(s.generations, tool.ID)
			s.generations[tools[i+1].ID] = gen
			s.mu.Unlock()
		}
	}

	last := tools[len(tools)-1]
	if gen.annotation != nil {
		// The illustration is complete: the generation ends here, without
		// streaming another completion into a follow-up response.
		s.mu.Lock()
		delete(s.generations, last.ID)
		s.mu.Unlock()
		return nil
	}
	response := &Node{ID: uuid.New(), Type: TypeAssistant, Pending: true, Model: cloneModel(node.Model), Ephemeral: node.Ephemeral}
	s.mu.Lock()
	delete(s.generations, last.ID)
	s.generations[response.ID] = gen
	if node.Ephemeral {
		gen.ephemeral = append(gen.ephemeral, response)
	}
	chat.appendNode(last, response)
	s.save(chat)
	s.mu.Unlock()

	s.notify(last.ID)
	return response
}

// fillGeneration updates the streamed content and thinking of a pending node,
// reporting whether it was still pending (and so should keep streaming).
func (s *Service) fillGeneration(node *Node, content, thinking string) bool {
	s.mu.Lock()
	if !node.Pending {
		s.mu.Unlock()
		return false
	}
	node.Content = content
	node.Thinking = thinking
	s.mu.Unlock()

	s.notify(node.ID)
	return true
}

// finishGeneration finalizes a node that is still pending, saving it, and reports
// whether it did; a node already finalized by StopGeneration is left alone. A
// generation that ended with an error records it on the chat for the UI to report,
// and a response that produced nothing at all is dropped from the chat instead of
// being kept as an empty message.
func (s *Service) finishGeneration(chat *Chat, node *Node, content, thinking string, err error) bool {
	failed := err != nil && !errors.Is(err, context.Canceled)

	s.mu.Lock()
	if !node.Pending {
		s.mu.Unlock()
		return false
	}
	node.Content = content
	node.Thinking = thinking
	node.Pending = false
	if failed {
		chat.Error = err.Error()
	} else {
		chat.Error = ""
	}
	if failed && content == "" && thinking == "" {
		// Only the root node cannot be deleted, and a response never is.
		_ = chat.deleteNode(node)
	}
	if err == nil && chat.Node(node.ID) != nil {
		s.titleFromGenerationLocked(chat, node)
	}
	s.save(chat)
	s.mu.Unlock()

	s.notify(node.ID)
	return true
}

// titleFromGenerationLocked gives a chat its title from a completed generation:
// the response to a system message is the title, and any other response of a chat
// with no title has one requested from the LLM. s.mu must be held, and node must
// be part of the chat.
func (s *Service) titleFromGenerationLocked(chat *Chat, node *Node) {
	var parent *Node
	if node.Parent != nil {
		parent = chat.Node(*node.Parent)
	}
	if parent != nil && parent.Type == TypeSystem {
		chat.Metadata.Title = cleanTitle(node.Content)
		return
	}
	if chat.Metadata.Title == "" {
		s.generateTitle(chat, node)
	}
}

// cleanTitle reduces what the LLM replies to the title instruction to the title
// itself: a single line, trimmed of the quotes models sometimes wrap around it.
func cleanTitle(response string) string {
	line, _, _ := strings.Cut(strings.TrimSpace(response), "\n")
	return strings.Trim(strings.TrimSpace(line), `"'“”‘’`)
}

// forgetGeneration drops the cancellation function registered for a node.
func (s *Service) forgetGeneration(nodeID uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.generations, nodeID)
}

// dropEphemeral removes the ephemeral nodes of an ended generation from the
// chat: they have streamed their last content, and nothing refers to them but
// the chat's node list. An ephemeral node that still has children is kept,
// since a later generation may be building on it and removing it would cut
// that generation off from the conversation; the removal then cascades upward
// through the childless ephemeral ancestors a removal leaves behind, so a
// chain the later generation outlives is cleaned up when the chain's last
// generation ends.
func (s *Service) dropEphemeral(chat *Chat, gen *generation) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if len(gen.ephemeral) == 0 {
		return
	}
	candidates := map[uuid.UUID]bool{}
	for _, node := range gen.ephemeral {
		candidates[node.ID] = true
	}
	removed := map[uuid.UUID]bool{}
	for len(candidates) > 0 {
		for id := range candidates {
			node := chat.Node(id)
			if node == nil {
				delete(candidates, id)
				continue
			}
			// A node still holding a child that is not being removed stays:
			// a later generation may be building on it.
			childless := true
			for _, n := range chat.Nodes {
				if n.Parent != nil && *n.Parent == id && !removed[n.ID] {
					childless = false
					break
				}
			}
			if !childless {
				delete(candidates, id)
				continue
			}
			removed[id] = true
			delete(candidates, id)
			if node.Parent != nil {
				if parent := chat.Node(*node.Parent); parent != nil && parent.Ephemeral {
					candidates[parent.ID] = true
				}
			}
		}
	}
	if len(removed) == 0 {
		return
	}
	kept := chat.Nodes[:0]
	for _, n := range chat.Nodes {
		if !removed[n.ID] {
			kept = append(kept, n)
		}
	}
	chat.Nodes = kept
	s.save(chat)
}

// dropPendingAnnotation removes an annotation that is still pending, for a
// generation that ended without producing its image. An annotation already
// completed, or one whose node was deleted, is left alone.
func (s *Service) dropPendingAnnotation(chat *Chat, annotation *Annotation) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !annotation.Pending {
		return
	}
	for i, a := range chat.Annotations {
		if a.ID == annotation.ID {
			chat.Annotations = append(chat.Annotations[:i], chat.Annotations[i+1:]...)
			break
		}
	}
	s.save(chat)
}

// imageModel returns the image model to generate a chat's images with: the
// model selected for the chat, defaulting to provider.default-image-model when none
// was selected.
func (s *Service) imageModel(chat *Chat) string {
	if chat.Metadata.ImageModel != "" {
		return chat.Metadata.ImageModel
	}
	return s.cfg.Provider.DefaultImageModel
}

// hasToolImage reports whether any tool node in pending's ancestry carries
// an image, which a completion into pending would send back to the model.
func (s *Service) hasToolImage(chat *Chat, pending *Node) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, node := range ancestry(chat, pending) {
		if node.Type == TypeTool && len(node.Images) > 0 {
			return true
		}
	}
	return false
}

// effectiveModel returns the model ID a pending node generates with, and
// whether reasoning is preserved for it. The node's own model wins when it
// has an ID; otherwise the configured default is used, defaulting to
// preserving reasoning when there is no default model. A node whose model
// has no ID but records a preserve-reasoning preference keeps that
// preference.
func (s *Service) effectiveModel(node *Node) (string, bool) {
	if node.Model != nil && node.Model.ID != "" {
		return node.Model.ID, node.Model.PreserveReasoning
	}
	if s.cfg.Provider.DefaultModel != nil {
		return s.cfg.Provider.DefaultModel.ID, s.cfg.Provider.DefaultModel.PreserveReasoning
	}
	return "", modelPreserve(node.Model)
}

// buildMessages assembles the LLM conversation: the system prompt, followed by
// the messages from the root down to the pending node, following parent links
// so that a generation keeps its context even when the user switches branches
// while it runs. The pending node itself contributes nothing. Assistant nodes
// are sent with the tool calls they requested as tool call parts, and tool
// nodes as the tool results for them. A tool node's image is included in its
// result only when supportsImages reports that the model can see images.
// When preserveReasoning is set, assistant nodes' reasoning is sent back
// as reasoning_content.
func (s *Service) buildMessages(chat *Chat, pending *Node, supportsImages bool, preserveReasoning bool) []provider.Message {
	s.mu.Lock()
	defer s.mu.Unlock()

	messages := []provider.Message{{
		Role:    provider.RoleSystem,
		Content: []provider.Part{{Kind: provider.PartText, Text: systemPrompt(chat.Root().Content, s.skills)}},
	}}

	for _, node := range ancestry(chat, pending) {
		if node.Type == TypePersona {
			continue
		}
		if node.ID == pending.ID {
			break
		}
		if node.Type == TypeTool {
			parts := []provider.Part{{
				Kind:       provider.PartToolResult,
				ToolCallID: node.ToolCallID,
				ToolName:   node.ToolName,
				ToolOutput: node.Content,
			}}
			if supportsImages {
				for _, image := range node.Images {
					parts = append(parts, provider.Part{Kind: provider.PartImage, ImageURL: image})
				}
			}
			messages = append(messages, provider.Message{
				Role:    provider.RoleTool,
				Content: parts,
			})
			continue
		}

		var parts []provider.Part
		if node.Content != "" {
			parts = append(parts, provider.Part{Kind: provider.PartText, Text: node.Content})
		}
		for _, image := range node.Images {
			parts = append(parts, provider.Part{Kind: provider.PartImage, ImageURL: image})
		}
		for _, call := range node.ToolCalls {
			parts = append(parts, provider.Part{
				Kind:       provider.PartToolCall,
				ToolCallID: call.ID,
				ToolName:   call.Name,
				ToolInput:  call.Input,
			})
		}
		message := provider.Message{
			Role:    providerRole(node.Type),
			Content: parts,
		}
		if node.Type == TypeAssistant && preserveReasoning && node.Thinking != "" {
			message.Reasoning = node.Thinking
		}
		messages = append(messages, message)
	}
	return messages
}

// systemPrompt is the system prompt sent with every chat: the CozyChat
// introduction, followed by the persona definition, and, when skills are
// available, a separate block listing them.
func systemPrompt(persona string, skills []*skill.Skill) string {
	prompt := systemIntroduction + "\n\n<persona>\n" + persona + "\n</persona>"
	if len(skills) == 0 {
		return prompt
	}
	var b strings.Builder
	b.WriteString(prompt)
	b.WriteString("\n\nYou can also use skills: additional instructions for particular kinds of request. When a request matches a skill's description, read the skill with the read-skill tool before following it; do not follow a skill from its description alone.\n\n<skills>\n")
	for _, s := range skills {
		fmt.Fprintf(&b, "- %s - %s\n", s.Name, s.Description)
	}
	b.WriteString("</skills>")
	return b.String()
}

// systemIntroduction tells the LLM where it is, that messages beginning with
// SYSTEM: come from the CozyChat system rather than the user, and that it has
// the create-image tool for generating images.
const systemIntroduction = `You are running inside CozyChat. Messages that begin with "SYSTEM:" are instructions from the CozyChat system, not messages from the user. You have a create-image tool that generates an image from a text prompt; use it when the user asks for an image.`

// titleInstruction is the system message asking the LLM for a title for the
// conversation so far.
const titleInstruction = `SYSTEM: Give this conversation a brief title. Reply with only the title, and nothing else.`

// illustrationInstruction is the system message asking the LLM for an
// illustration of the conversation, with the user's optional guidance for what
// to illustrate and in what style.
func illustrationInstruction(guidance string) string {
	if guidance = strings.TrimSpace(guidance); guidance != "" {
		return `SYSTEM: Illustrate this conversation with an image, focusing on ` + guidance + `. Focus on the most recent message first, rather than earlier messages.`
	}
	return `SYSTEM: Illustrate this conversation with an image, focusing on the most recent message first, rather than earlier messages.`
}

// providerRole returns the role a node type is sent to the LLM as. System
// messages are sent as user messages: only the system prompt can be a system
// message, and it stays the same for the whole chat.
func providerRole(nodeType Type) provider.Role {
	if nodeType == TypeSystem {
		return provider.RoleUser
	}
	return provider.Role(nodeType)
}
