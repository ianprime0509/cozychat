package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"time"

	"uuid"

	_ "modernc.org/sqlite"
)

// Store persists chats in a SQLite database. Chats, nodes, annotations, and
// the selections that resolve the visible path live in separate tables, and a
// save writes only what changed since the last one: nodes and annotations are
// immutable once written, so a save writes only the ones added or removed
// since then, along with the chat's metadata row and any selection changes.
// Pending nodes and annotations exist only in memory, ephemeral nodes belong
// to the chat only while their generation runs, and the generation error is
// reported from memory alone, so none of them are written.
//
// A Store is not safe for concurrent use: the chat service holds its lock for
// the duration of every call.
type Store struct {
	db *sql.DB

	// persisted records, for each chat, the content IDs already written to
	// the database, so that the next save can write only what changed.
	persisted map[uuid.UUID]persistedChat
}

// persistedChat is the set of a chat's content IDs already written to the
// database.
type persistedChat struct {
	nodes       map[uuid.UUID]struct{}
	annotations map[uuid.UUID]struct{}
	selections  map[uuid.UUID]uuid.UUID
}

// OpenStore opens the database at path, creating its directory and schema if
// needed.
func OpenStore(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", path)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	for _, pragma := range []string{
		"PRAGMA journal_mode = WAL",
		"PRAGMA foreign_keys = ON",
		"PRAGMA busy_timeout = 5000",
	} {
		if _, err := db.Exec(pragma); err != nil {
			db.Close()
			return nil, err
		}
	}
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, err
	}
	if err := migrate(db); err != nil {
		db.Close()
		return nil, err
	}

	return &Store{db: db, persisted: map[uuid.UUID]persistedChat{}}, nil
}

// schemaVersion is the database schema version this build expects. The
// schema constant above creates the version 0 schema; migrations bring
// older databases up to schemaVersion.
const schemaVersion = 1

// migrations[i] upgrades the database from schema version i to i+1.
var migrations = [][]string{
	{
		`ALTER TABLE chats ADD COLUMN model_preserve_reasoning INTEGER NOT NULL DEFAULT 0`,
		`ALTER TABLE nodes ADD COLUMN model_preserve_reasoning INTEGER NOT NULL DEFAULT 0`,
	},
}

func migrate(db *sql.DB) error {
	var version int
	if err := db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if version > schemaVersion {
		return fmt.Errorf("database schema version %d is newer than supported version %d", version, schemaVersion)
	}
	for ; version < schemaVersion; version++ {
		tx, err := db.BeginTx(context.Background(), nil)
		if err != nil {
			return err
		}
		for _, stmt := range migrations[version] {
			if _, err := tx.Exec(stmt); err != nil {
				tx.Rollback()
				return err
			}
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, version+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

const schema = `
CREATE TABLE IF NOT EXISTS chats (
	id          TEXT PRIMARY KEY,
	title       TEXT NOT NULL DEFAULT '',
	model       TEXT NOT NULL DEFAULT '',
	image_model TEXT NOT NULL DEFAULT '',
	updated     TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS nodes (
	id           TEXT PRIMARY KEY,
	chat_id      TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	type         TEXT NOT NULL,
	content      TEXT NOT NULL DEFAULT '',
	thinking     TEXT NOT NULL DEFAULT '',
	parent       TEXT,
	model        TEXT NOT NULL DEFAULT '',
	images       TEXT NOT NULL DEFAULT '[]',
	tool_calls   TEXT NOT NULL DEFAULT '[]',
	tool_call_id TEXT NOT NULL DEFAULT '',
	tool_name    TEXT NOT NULL DEFAULT '',
	seq          INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS nodes_by_chat ON nodes(chat_id, seq);
CREATE TABLE IF NOT EXISTS annotations (
	id       TEXT PRIMARY KEY,
	chat_id  TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	type     TEXT NOT NULL,
	node_id  TEXT NOT NULL,
	content  TEXT NOT NULL DEFAULT '',
	seq      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS annotations_by_chat ON annotations(chat_id, seq);
CREATE TABLE IF NOT EXISTS selections (
	chat_id TEXT NOT NULL REFERENCES chats(id) ON DELETE CASCADE,
	parent  TEXT NOT NULL,
	child   TEXT NOT NULL,
	PRIMARY KEY (chat_id, parent)
);
`

// LoadChats reads all chats from the database, with their nodes, annotations,
// and selections, most recently updated first.
func (s *Store) LoadChats() (map[string]*Chat, error) {
	chats := map[string]*Chat{}

	rows, err := s.db.Query(`SELECT id, title, model, model_preserve_reasoning, image_model, updated FROM chats`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, title, model, imageModel, updated string
		var modelPreserve int
		if err := rows.Scan(&id, &title, &model, &modelPreserve, &imageModel, &updated); err != nil {
			return nil, err
		}
		chatID, err := uuid.Parse(id)
		if err != nil {
			return nil, fmt.Errorf("parse chat id %q: %w", id, err)
		}
		updatedAt, err := time.Parse(time.RFC3339Nano, updated)
		if err != nil {
			return nil, fmt.Errorf("parse updated time of chat %s: %w", id, err)
		}
		chats[id] = &Chat{
			ID: chatID,
			Metadata: Metadata{
				Title:            title,
				Model:            storedModel(model, modelPreserve),
				ImageModel:       imageModel,
				SelectedChildren: map[uuid.UUID]uuid.UUID{},
				Updated:          updatedAt,
			},
		}
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}

	nodeRows, err := s.db.Query(`SELECT id, chat_id, type, content, thinking, parent, model, model_preserve_reasoning, images, tool_calls, tool_call_id, tool_name FROM nodes ORDER BY chat_id, seq`)
	if err != nil {
		return nil, err
	}
	defer nodeRows.Close()
	for nodeRows.Next() {
		var (
			id, chatID, nodeType, content, thinking, model  string
			modelPreserve                                   int
			parent, toolCallID, toolName, images, toolCalls sql.NullString
		)
		if err := nodeRows.Scan(&id, &chatID, &nodeType, &content, &thinking, &parent, &model, &modelPreserve, &images, &toolCalls, &toolCallID, &toolName); err != nil {
			return nil, err
		}
		chat, ok := chats[chatID]
		if !ok {
			return nil, fmt.Errorf("node %s belongs to unknown chat %s", id, chatID)
		}
		node := &Node{
			ID:         mustParse(id),
			Type:       Type(nodeType),
			Content:    content,
			Thinking:   thinking,
			Model:      storedModel(model, modelPreserve),
			ToolCallID: toolCallID.String,
			ToolName:   toolName.String,
		}
		if parent.Valid {
			nodeParent := mustParse(parent.String)
			node.Parent = &nodeParent
		}
		if images.Valid && images.String != "" && images.String != "[]" {
			if err := json.Unmarshal([]byte(images.String), &node.Images); err != nil {
				return nil, fmt.Errorf("parse images of node %s: %w", id, err)
			}
		}
		if toolCalls.Valid && toolCalls.String != "" && toolCalls.String != "[]" {
			if err := json.Unmarshal([]byte(toolCalls.String), &node.ToolCalls); err != nil {
				return nil, fmt.Errorf("parse tool calls of node %s: %w", id, err)
			}
		}
		chat.Nodes = append(chat.Nodes, node)
	}
	if err := nodeRows.Close(); err != nil {
		return nil, err
	}

	annotationRows, err := s.db.Query(`SELECT id, chat_id, type, node_id, content FROM annotations ORDER BY chat_id, seq`)
	if err != nil {
		return nil, err
	}
	defer annotationRows.Close()
	for annotationRows.Next() {
		var id, chatID, annotationType, nodeID, content string
		if err := annotationRows.Scan(&id, &chatID, &annotationType, &nodeID, &content); err != nil {
			return nil, err
		}
		chat, ok := chats[chatID]
		if !ok {
			return nil, fmt.Errorf("annotation %s belongs to unknown chat %s", id, chatID)
		}
		chat.Annotations = append(chat.Annotations, &Annotation{
			ID:      mustParse(id),
			Type:    AnnotationType(annotationType),
			NodeID:  mustParse(nodeID),
			Content: content,
		})
	}
	if err := annotationRows.Close(); err != nil {
		return nil, err
	}

	selectionRows, err := s.db.Query(`SELECT chat_id, parent, child FROM selections`)
	if err != nil {
		return nil, err
	}
	defer selectionRows.Close()
	for selectionRows.Next() {
		var chatID, parent, child string
		if err := selectionRows.Scan(&chatID, &parent, &child); err != nil {
			return nil, err
		}
		chat, ok := chats[chatID]
		if !ok {
			return nil, fmt.Errorf("selection belongs to unknown chat %s", chatID)
		}
		chat.Metadata.SelectedChildren[mustParse(parent)] = mustParse(child)
	}
	if err := selectionRows.Close(); err != nil {
		return nil, err
	}

	for id, chat := range chats {
		chat.rebuild()
		chatID, err := uuid.Parse(id)
		if err != nil {
			return nil, err
		}
		s.persisted[chatID] = persistedChat{
			nodes:       nodeIDSet(chat.Nodes),
			annotations: annotationIDSet(chat.Annotations),
			selections:  maps.Clone(chat.Metadata.SelectedChildren),
		}
	}

	return chats, nil
}

// SaveChat writes a chat to the database, writing only what changed since the
// last save: the chat's metadata row, the nodes and annotations added or
// removed since then, and the selections that changed.
func (s *Store) SaveChat(chat *Chat) error {

	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`INSERT INTO chats (id, title, model, model_preserve_reasoning, image_model, updated) VALUES (?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET title = excluded.title, model = excluded.model, model_preserve_reasoning = excluded.model_preserve_reasoning, image_model = excluded.image_model, updated = excluded.updated`,
		chat.ID.String(), chat.Metadata.Title, modelID(chat.Metadata.Model), boolToInt(modelPreserve(chat.Metadata.Model)), chat.Metadata.ImageModel, chat.Metadata.Updated.Format(time.RFC3339Nano)); err != nil {
		return err
	}

	nodes, err := s.syncNodes(tx, chat)
	if err != nil {
		return err
	}
	annotations, err := s.syncAnnotations(tx, chat)
	if err != nil {
		return err
	}
	selections, err := s.syncSelections(tx, chat)
	if err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	s.persisted[chat.ID] = persistedChat{nodes: nodes, annotations: annotations, selections: selections}
	return nil
}

// syncNodes writes the nodes of a chat that are not in the database yet and
// removes the ones that are no longer in the chat, returning the set of node
// IDs the database now holds for it.
func (s *Store) syncNodes(tx *sql.Tx, chat *Chat) (map[uuid.UUID]struct{}, error) {
	prev := s.persisted[chat.ID].nodes

	kept := map[uuid.UUID]struct{}{}
	var nextSeq int64 = -1
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), -1) FROM nodes WHERE chat_id = ?`, chat.ID.String()).Scan(&nextSeq); err != nil {
		return nil, err
	}
	nextSeq++

	for _, node := range chat.Nodes {
		if node.Pending || node.Ephemeral {
			continue
		}
		kept[node.ID] = struct{}{}
		if _, ok := prev[node.ID]; ok {
			continue
		}
		images, err := json.Marshal(node.Images)
		if err != nil {
			return nil, err
		}
		toolCalls, err := json.Marshal(node.ToolCalls)
		if err != nil {
			return nil, err
		}
		var parent any
		if node.Parent != nil {
			parent = node.Parent.String()
		}
		if _, err := tx.Exec(`INSERT INTO nodes (id, chat_id, type, content, thinking, parent, model, model_preserve_reasoning, images, tool_calls, tool_call_id, tool_name, seq)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			node.ID.String(), chat.ID.String(), string(node.Type), node.Content, node.Thinking, parent, modelID(node.Model), boolToInt(modelPreserve(node.Model)),
			string(images), string(toolCalls), node.ToolCallID, node.ToolName, nextSeq); err != nil {
			return nil, err
		}
		nextSeq++
	}

	for id := range prev {
		if _, ok := kept[id]; ok {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM nodes WHERE id = ?`, id.String()); err != nil {
			return nil, err
		}
	}

	return kept, nil
}

// syncAnnotations writes the annotations of a chat that are not in the database
// yet and removes the ones that are no longer in the chat, returning the set
// of annotation IDs the database now holds for it.
func (s *Store) syncAnnotations(tx *sql.Tx, chat *Chat) (map[uuid.UUID]struct{}, error) {
	prev := s.persisted[chat.ID].annotations

	kept := map[uuid.UUID]struct{}{}
	var nextSeq int64 = -1
	if err := tx.QueryRow(`SELECT COALESCE(MAX(seq), -1) FROM annotations WHERE chat_id = ?`, chat.ID.String()).Scan(&nextSeq); err != nil {
		return nil, err
	}
	nextSeq++

	for _, annotation := range chat.Annotations {
		if annotation.Pending {
			continue
		}
		kept[annotation.ID] = struct{}{}
		if _, ok := prev[annotation.ID]; ok {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO annotations (id, chat_id, type, node_id, content, seq) VALUES (?, ?, ?, ?, ?, ?)`,
			annotation.ID.String(), chat.ID.String(), string(annotation.Type), annotation.NodeID.String(), annotation.Content, nextSeq); err != nil {
			return nil, err
		}
		nextSeq++
	}

	for id := range prev {
		if _, ok := kept[id]; ok {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM annotations WHERE id = ?`, id.String()); err != nil {
			return nil, err
		}
	}

	return kept, nil
}

// syncSelections writes the selections of a chat that are not in the database
// yet and removes the ones that are no longer in the chat, returning the
// selections the database now holds for it.
func (s *Store) syncSelections(tx *sql.Tx, chat *Chat) (map[uuid.UUID]uuid.UUID, error) {
	prev := s.persisted[chat.ID].selections

	kept := map[uuid.UUID]uuid.UUID{}
	for parent, child := range chat.Metadata.SelectedChildren {
		kept[parent] = child
		if prev[parent] == child {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO selections (chat_id, parent, child) VALUES (?, ?, ?)
			ON CONFLICT(chat_id, parent) DO UPDATE SET child = excluded.child`,
			chat.ID.String(), parent.String(), child.String()); err != nil {
			return nil, err
		}
	}
	for parent := range prev {
		if _, ok := kept[parent]; ok {
			continue
		}
		if _, err := tx.Exec(`DELETE FROM selections WHERE chat_id = ? AND parent = ?`, chat.ID.String(), parent.String()); err != nil {
			return nil, err
		}
	}

	return kept, nil
}

// InsertChat writes a chat and all of its content to the database in one
// transaction, for importing a chat that has never been saved before.
func (s *Store) InsertChat(chat *Chat) error {
	tx, err := s.db.BeginTx(context.Background(), nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()

	if _, err := tx.Exec(`INSERT INTO chats (id, title, model, model_preserve_reasoning, image_model, updated) VALUES (?, ?, ?, ?, ?, ?)`,
		chat.ID.String(), chat.Metadata.Title, modelID(chat.Metadata.Model), boolToInt(modelPreserve(chat.Metadata.Model)), chat.Metadata.ImageModel, chat.Metadata.Updated.Format(time.RFC3339Nano)); err != nil {
		return err
	}

	var seq int64
	for _, node := range chat.Nodes {
		images, err := json.Marshal(node.Images)
		if err != nil {
			return err
		}
		toolCalls, err := json.Marshal(node.ToolCalls)
		if err != nil {
			return err
		}
		var parent any
		if node.Parent != nil {
			parent = node.Parent.String()
		}
		if _, err := tx.Exec(`INSERT INTO nodes (id, chat_id, type, content, thinking, parent, model, model_preserve_reasoning, images, tool_calls, tool_call_id, tool_name, seq)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			node.ID.String(), chat.ID.String(), string(node.Type), node.Content, node.Thinking, parent, modelID(node.Model), boolToInt(modelPreserve(node.Model)),
			string(images), string(toolCalls), node.ToolCallID, node.ToolName, seq); err != nil {
			return err
		}
		seq++
	}

	for _, annotation := range chat.Annotations {
		if _, err := tx.Exec(`INSERT INTO annotations (id, chat_id, type, node_id, content, seq) VALUES (?, ?, ?, ?, ?, ?)`,
			annotation.ID.String(), chat.ID.String(), string(annotation.Type), annotation.NodeID.String(), annotation.Content, seq); err != nil {
			return err
		}
		seq++
	}

	for parent, child := range chat.Metadata.SelectedChildren {
		if _, err := tx.Exec(`INSERT INTO selections (chat_id, parent, child) VALUES (?, ?, ?)`,
			chat.ID.String(), parent.String(), child.String()); err != nil {
			return err
		}
	}

	if err := tx.Commit(); err != nil {
		return err
	}
	s.persisted[chat.ID] = persistedChat{
		nodes:       nodeIDSet(chat.Nodes),
		annotations: annotationIDSet(chat.Annotations),
		selections:  maps.Clone(chat.Metadata.SelectedChildren),
	}
	return nil
}

// DeleteChat removes a chat and, through the schema's cascading deletes, all
// of its nodes, annotations, and selections.
func (s *Store) DeleteChat(id uuid.UUID) error {
	if _, err := s.db.Exec(`DELETE FROM chats WHERE id = ?`, id.String()); err != nil {
		return err
	}
	delete(s.persisted, id)
	return nil
}

// Close closes the database.
func (s *Store) Close() error { return s.db.Close() }

func nodeIDSet(nodes []*Node) map[uuid.UUID]struct{} {
	set := make(map[uuid.UUID]struct{}, len(nodes))
	for _, node := range nodes {
		set[node.ID] = struct{}{}
	}
	return set
}

func annotationIDSet(annotations []*Annotation) map[uuid.UUID]struct{} {
	set := make(map[uuid.UUID]struct{}, len(annotations))
	for _, annotation := range annotations {
		set[annotation.ID] = struct{}{}
	}
	return set
}

func mustParse(s string) uuid.UUID {
	return uuid.MustParse(s)
}

// storedModel converts a stored model ID and preserve-reasoning flag to a
// Model, returning nil when there is no model and no flag to record.
func storedModel(id string, preserve int) *Model {
	if id == "" && preserve == 0 {
		return nil
	}
	return &Model{ID: id, PreserveReasoning: preserve != 0}
}
