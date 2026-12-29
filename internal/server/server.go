// Package server exposes the CozyChat HTTP API under /api/ and, when given a UI
// filesystem, serves the production web UI build at the root.
//
// All API routes communicate via JSON. Streaming message updates are delivered
// as an event stream (text/event-stream) of full message JSON objects,
// terminated by an `event: done` carrying the chat's generation error, if any.
package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"net/http"
	"path"
	"strconv"
	"strings"

	"uuid"

	"ianjohnson.dev/cozychat/internal/chat"
	"ianjohnson.dev/cozychat/internal/persona"
)

// Server wires the chat and persona services into an HTTP handler.
type Server struct {
	chats    *chat.Service
	personas string
	mux      *http.ServeMux
}

// New creates a server exposing the given chat service, reading personas from
// personasDir and serving the production UI build from uiFS. Pass a nil uiFS to
// serve only the API.
func New(chats *chat.Service, personasDir string, uiFS fs.FS) *Server {
	s := &Server{
		chats:    chats,
		personas: personasDir,
		mux:      http.NewServeMux(),
	}
	if uiFS != nil {
		s.mux.Handle("/", spaFileServer(uiFS))
	}

	s.mux.HandleFunc("GET /api/chats", s.handleListChats)
	s.mux.HandleFunc("POST /api/chats", s.handleCreateChat)
	s.mux.HandleFunc("POST /api/chats/import", s.handleImportChat)
	s.mux.HandleFunc("GET /api/chats/{chat}", s.handleGetChat)
	s.mux.HandleFunc("DELETE /api/chats/{chat}", s.handleDeleteChat)
	s.mux.HandleFunc("GET /api/chats/{chat}/export", s.handleExportChat)
	s.mux.HandleFunc("POST /api/chats/{chat}/title", s.handleSetTitle)
	s.mux.HandleFunc("POST /api/chats/{chat}/title/generate", s.handleGenerateTitle)
	s.mux.HandleFunc("POST /api/chats/{chat}/illustrate", s.handleIllustrate)
	s.mux.HandleFunc("POST /api/chats/{chat}/nodes/{node}/illustrate", s.handleIllustrateNode)
	s.mux.HandleFunc("POST /api/chats/{chat}/model", s.handleSetModel)
	s.mux.HandleFunc("POST /api/chats/{chat}/preserve-reasoning", s.handleSetPreserveReasoning)
	s.mux.HandleFunc("POST /api/chats/{chat}/image-model", s.handleSetImageModel)
	s.mux.HandleFunc("POST /api/chats/{chat}/messages/{message}/responses", s.handleRespond)
	s.mux.HandleFunc("GET /api/chats/{chat}/messages/{message}", s.handleMessageStream)
	s.mux.HandleFunc("POST /api/chats/{chat}/messages/{message}/stop", s.handleStopMessage)
	s.mux.HandleFunc("POST /api/chats/{chat}/nodes", s.handleAppendNode)
	s.mux.HandleFunc("DELETE /api/chats/{chat}/nodes/{node}", s.handleDeleteNode)
	s.mux.HandleFunc("DELETE /api/chats/{chat}/annotations/{annotation}", s.handleDeleteAnnotation)
	s.mux.HandleFunc("GET /api/chats/{chat}/images/{owner}/{ref}", s.handleImage)
	s.mux.HandleFunc("POST /api/chats/{chat}/nodes/{node}/regenerate", s.handleRegenerate)
	s.mux.HandleFunc("POST /api/chats/{chat}/nodes/{node}/select-child", s.handleSelectChild)
	s.mux.HandleFunc("GET /api/personas", s.handleListPersonas)
	s.mux.HandleFunc("GET /api/personas/{persona}", s.handleGetPersona)
	s.mux.HandleFunc("GET /api/models", s.handleListModels)

	return s
}

// Handler returns the HTTP handler for the server.
func (s *Server) Handler() http.Handler { return s.mux }

// spaFileServer serves files from fsys, falling back to index.html for GET
// requests to unknown paths so that client-side routes work.
func spaFileServer(fsys fs.FS) http.Handler {
	fileServer := http.FileServerFS(fsys)

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
		if name != "" {
			if _, err := fs.Stat(fsys, name); err == nil {
				fileServer.ServeHTTP(w, r)
				return
			}
		}

		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.NotFound(w, r)
			return
		}
		data, err := fs.ReadFile(fsys, "index.html")
		if err != nil {
			http.NotFound(w, r)
			return
		}

		if strings.HasSuffix(r.URL.Path, ".html") {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
		}
		w.Write(data)
	})
}

func (s *Server) handleListChats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, map[string]any{"chats": s.chats.ListChats()})
}

func (s *Server) handleCreateChat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Persona    string  `json:"persona"`
		Definition *string `json:"definition"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	var c *chat.Chat
	var err error
	if body.Definition != nil {
		c, err = s.chats.CreateChatWithDefinition(*body.Definition)
	} else {
		c, err = s.chats.CreateChat(body.Persona)
	}
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

func (s *Server) handleGetChat(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	c := s.chats.GetChat(chatID)
	if c == nil {
		http.Error(w, "chat not found", http.StatusNotFound)
		return
	}
	writeJSON(w, c)
}

func (s *Server) handleDeleteChat(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	if err := s.chats.DeleteChat(chatID); err != nil {
		writeError(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleExportChat serves a chat in the JSON exchange format, for transfer:
// the whole chat with its images as data URLs and no pending or ephemeral
// content.
func (s *Server) handleExportChat(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	data, err := s.chats.ExportChat(chatID)
	if err != nil {
		if errors.Is(err, chat.ErrChatNotFound) {
			http.Error(w, "chat not found", http.StatusNotFound)
			return
		}
		writeError(w, r, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Content-Disposition", `attachment; filename="`+chatID.String()+`.json"`)
	w.Write(data)
}

// handleImportChat imports a chat in the JSON exchange format, keeping its ID,
// and responds with the imported chat.
func (s *Server) handleImportChat(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(r.Body)
	if err != nil {
		writeError(w, r, fmt.Errorf("read request body: %w", err))
		return
	}

	c, err := s.chats.ImportChat(data)
	if err != nil {
		if errors.Is(err, chat.ErrChatExists) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

func (s *Server) handleSetTitle(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Title string `json:"title"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	c, err := s.chats.SetTitle(chatID, body.Title)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

// handleGenerateTitle has the LLM title a chat and responds with the pending
// message whose reply becomes the title.
func (s *Server) handleGenerateTitle(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	node, err := s.chats.GenerateTitle(chatID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeNode(w, node)
}

// handleIllustrateNode has the LLM illustrate a chat up to the node named by
// the {node} path value, and responds with the pending message whose tool
// call generates the illustration.
func (s *Server) handleIllustrateNode(w http.ResponseWriter, r *http.Request) {
	chatID, nodeID, err := chatAndNode(r, "node")
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Guidance string `json:"guidance"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	node, err := s.chats.IllustrateNode(chatID, nodeID, body.Guidance)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeNode(w, node)
}

// handleIllustrate has the LLM illustrate a chat and responds with the pending
// message whose tool call generates the illustration.
func (s *Server) handleIllustrate(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Guidance string `json:"guidance"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	node, err := s.chats.Illustrate(chatID, body.Guidance)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeNode(w, node)
}

// handleMessageStream streams the full JSON of a message, sending each update as
// it arrives and terminating with `event: done` carrying the chat's generation
// error. A message dropped for having produced nothing ends the stream without a
// final message object.
func (s *Server) handleMessageStream(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	messageID, err := uuid.Parse(r.PathValue("message"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	c := s.chats.GetChat(chatID)
	if c == nil {
		http.Error(w, "chat not found", http.StatusNotFound)
		return
	}
	node := s.chats.GetNode(chatID, messageID)
	if node == nil {
		http.Error(w, "message not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")

	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	flusher.Flush()

	if !node.Pending {
		sendMessage(w, flusher, node)
		sendDone(w, flusher, c)
		return
	}

	unsubscribe, updates := s.chats.Subscribe(messageID)
	defer unsubscribe()

	sendMessage(w, flusher, node)
	for {
		select {
		case <-updates:
			node := s.chats.GetNode(chatID, messageID)
			if node == nil {
				sendDone(w, flusher, s.chats.GetChat(chatID))
				return
			}
			sendMessage(w, flusher, node)
			if !node.Pending {
				sendDone(w, flusher, s.chats.GetChat(chatID))
				return
			}
		case <-r.Context().Done():
			return
		}
	}
}

func sendMessage(w http.ResponseWriter, flusher http.Flusher, node *chat.Node) {
	data, err := json.Marshal(node.WithImageRefs())
	if err != nil {
		return
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	flusher.Flush()
}

// sendDone writes the stream terminator, carrying the chat's generation error so
// that the client can report it. EventSource only dispatches events carrying a
// data field, so the terminator always carries a JSON object.
func sendDone(w http.ResponseWriter, flusher http.Flusher, c *chat.Chat) {
	var generationError string
	if c != nil {
		generationError = c.Error
	}
	data, err := json.Marshal(map[string]string{"error": generationError})
	if err != nil {
		return
	}
	fmt.Fprintf(w, "event: done\ndata: %s\n\n", data)
	flusher.Flush()
}

// handleStopMessage finalizes a streaming message, keeping the content streamed
// so far.
func (s *Server) handleStopMessage(w http.ResponseWriter, r *http.Request) {
	chatID, messageID, err := chatAndNode(r, "message")
	if err != nil {
		writeError(w, r, err)
		return
	}

	node, err := s.chats.StopGeneration(chatID, messageID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeNode(w, node)
}

// handleSetModel records the model selected for a chat.
func (s *Server) handleSetModel(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Model *chat.Model `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	c, err := s.chats.SetModel(chatID, body.Model)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

// handleSetPreserveReasoning records whether a chat preserves reasoning.
func (s *Server) handleSetPreserveReasoning(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		PreserveReasoning bool `json:"preserveReasoning"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	c, err := s.chats.SetPreserveReasoning(chatID, body.PreserveReasoning)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

// handleSetImageModel records the image model selected for a chat.
func (s *Server) handleSetImageModel(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	c, err := s.chats.SetImageModel(chatID, body.Model)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

// handleListModels reports the models available from the configured API.
func (s *Server) handleListModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.chats.ListModels(r.Context())
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, map[string]any{"models": models})
}

func (s *Server) handleRespond(w http.ResponseWriter, r *http.Request) {
	chatID, messageID, err := chatAndNode(r, "message")
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Content string      `json:"content"`
		Images  []string    `json:"images"`
		Model   *chat.Model `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	node, responseID, err := s.chats.Respond(chatID, messageID, body.Content, body.Images, body.Model)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, map[string]any{"message": node.WithImageRefs(), "responseId": responseID})
}

func (s *Server) handleAppendNode(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Parent  string      `json:"parent"`
		Type    chat.Type   `json:"type"`
		Content string      `json:"content"`
		Model   *chat.Model `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}
	parent, err := uuid.Parse(body.Parent)
	if err != nil {
		writeError(w, r, fmt.Errorf("invalid parent: %w", err))
		return
	}
	if body.Type != chat.TypeUser && body.Type != chat.TypeAssistant {
		writeError(w, r, fmt.Errorf("invalid node type %q", body.Type))
		return
	}

	node := s.chats.AppendNode(chatID, parent, body.Type, body.Content, body.Model)
	if node == nil {
		http.Error(w, "chat or parent not found", http.StatusNotFound)
		return
	}
	writeNode(w, node)
}

func (s *Server) handleDeleteNode(w http.ResponseWriter, r *http.Request) {
	chatID, nodeID, err := chatAndNode(r, "node")
	if err != nil {
		writeError(w, r, err)
		return
	}

	c, err := s.chats.DeleteNode(chatID, nodeID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

// handleImage serves the content of one of a chat's images, identified by the ID
// of the node or annotation holding it and by the ID of the image within it. The
// request asks for a preview of the image rather than the image itself with
// ?mode=preview. Nodes and annotations are immutable once created, and their IDs
// are never reused, so a cached response can never be stale.
func (s *Server) handleImage(w http.ResponseWriter, r *http.Request) {
	chatID, err := uuid.Parse(r.PathValue("chat"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	ownerID, err := uuid.Parse(r.PathValue("owner"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	ref, err := strconv.Atoi(r.PathValue("ref"))
	if err != nil {
		writeError(w, r, err)
		return
	}

	image, err := s.chats.GetImage(chatID, ownerID, ref, r.URL.Query().Get("mode") == "preview")
	if err != nil {
		writeError(w, r, err)
		return
	}
	if image == nil {
		http.Error(w, "image not found", http.StatusNotFound)
		return
	}

	w.Header().Set("Content-Type", image.ContentType)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Write(image.Data)
}

func (s *Server) handleDeleteAnnotation(w http.ResponseWriter, r *http.Request) {
	chatID, annotationID, err := chatAndNode(r, "annotation")
	if err != nil {
		writeError(w, r, err)
		return
	}

	c, err := s.chats.DeleteAnnotation(chatID, annotationID)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

func (s *Server) handleRegenerate(w http.ResponseWriter, r *http.Request) {
	chatID, nodeID, err := chatAndNode(r, "node")
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Model *chat.Model `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}

	node, err := s.chats.Regenerate(chatID, nodeID, body.Model)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeNode(w, node)
}

// handleSelectChild records the node in the request body as the displayed child
// of the node named by the {node} path value.
func (s *Server) handleSelectChild(w http.ResponseWriter, r *http.Request) {
	chatID, parentID, err := chatAndNode(r, "node")
	if err != nil {
		writeError(w, r, err)
		return
	}

	var body struct {
		Child string `json:"child"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, r, fmt.Errorf("decode request body: %w", err))
		return
	}
	child, err := uuid.Parse(body.Child)
	if err != nil {
		writeError(w, r, fmt.Errorf("invalid child: %w", err))
		return
	}

	c, err := s.chats.SelectChild(chatID, parentID, child)
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, c)
}

func (s *Server) handleListPersonas(w http.ResponseWriter, r *http.Request) {
	personas, err := persona.List(s.personas)
	if err != nil {
		writeError(w, r, err)
		return
	}

	summaries := []persona.Summary{}
	for _, p := range personas {
		summaries = append(summaries, p.Summary())
	}
	writeJSON(w, map[string]any{"personas": summaries})
}

func (s *Server) handleGetPersona(w http.ResponseWriter, r *http.Request) {
	p, err := persona.Get(s.personas, r.PathValue("persona"))
	if err != nil {
		writeError(w, r, err)
		return
	}
	writeJSON(w, p)
}

func chatAndNode(r *http.Request, paramName string) (chatID, nodeID uuid.UUID, err error) {
	chatID, err = uuid.Parse(r.PathValue("chat"))
	if err != nil {
		return uuid.Nil(), uuid.Nil(), err
	}
	nodeID, err = uuid.Parse(r.PathValue(paramName))
	if err != nil {
		return uuid.Nil(), uuid.Nil(), err
	}
	return chatID, nodeID, nil
}

// writeNode writes a node for the API, with its images reported as references
// rather than as the images themselves.
func writeNode(w http.ResponseWriter, node *chat.Node) { writeJSON(w, node.WithImageRefs()) }

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("cozychat: encode response: %v", err)
	}
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	log.Printf("cozychat: %s %s: %v", r.Method, r.URL.Path, err)
	http.Error(w, http.StatusText(http.StatusInternalServerError), http.StatusInternalServerError)
}
