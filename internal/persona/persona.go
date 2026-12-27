// Package persona handles CozyChat personas: Markdown files with optional YAML
// frontmatter, stored in $XDG_DATA_HOME/cozychat/personas.
//
// A persona's ID is the name of its Markdown file minus the .md extension. The
// frontmatter name and description are presentation-only; the Markdown body is
// the persona definition, which the system prompt puts in a <persona> block after
// the CozyChat introduction.
package persona

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Persona is a persona definition.
type Persona struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Definition  string `json:"definition"`
}

// Summary is a persona as returned by the chat listing endpoints: the persona
// without its definition.
type Summary struct {
	ID          string `json:"id"`
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
}

// Summary returns the persona as presented when choosing a persona: the name,
// falling back to the ID when no name is set.
func (p *Persona) Summary() Summary {
	return Summary{ID: p.ID, Name: p.Name, Description: p.Description}
}

// PresentName returns the name for the persona, falling back to its ID when the
// frontmatter has no name.
func (s Summary) PresentName() string {
	if s.Name != "" {
		return s.Name
	}
	return s.ID
}

const (
	frontmatterDelim = "---"

	defaultPersonaID   = "assistant"
	defaultPersonaFile = `---
name: Assistant
description: Your helpful AI assistant.
---

You are a helpful assistant.
`
)

// EnsureDefault writes the default assistant persona to dir if dir contains no
// persona files, so that at least one persona is always available.
func EnsureDefault(dir string) error {
	personas, err := List(dir)
	if err != nil {
		return err
	}
	if len(personas) > 0 {
		return nil
	}

	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, defaultPersonaID+".md"), []byte(defaultPersonaFile), 0o644)
}

// List returns all personas in dir, sorted by ID. Files other than .md files are
// ignored, as are files without a readable persona definition.
func List(dir string) ([]*Persona, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var personas []*Persona
	for _, entry := range entries {
		if entry.IsDir() || filepath.Ext(entry.Name()) != ".md" {
			continue
		}
		p, err := Get(dir, strings.TrimSuffix(entry.Name(), ".md"))
		if err != nil {
			return nil, err
		}
		personas = append(personas, p)
	}

	return personas, nil
}

// Get loads the persona with the given ID from dir.
func Get(dir, id string) (*Persona, error) {
	path := filepath.Join(dir, id+".md")

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read persona %q: %w", id, err)
	}

	p := &Persona{ID: id}
	var nd nameDesc
	if err := parseMarkdown(string(data), &nd, &p.Definition); err != nil {
		return nil, fmt.Errorf("parse persona %q: %w", id, err)
	}
	p.Name = nd.Name
	p.Description = nd.Description
	return p, nil
}

type nameDesc struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// parseMarkdown splits a persona file into its YAML frontmatter (into out) and
// its Markdown body (into body). Files without frontmatter are entirely body.
func parseMarkdown(content string, out *nameDesc, body *string) error {
	if !strings.HasPrefix(content, frontmatterDelim+"\n") {
		*body = strings.TrimSpace(content)
		return nil
	}

	rest := content[len(frontmatterDelim)+1:]
	end := strings.Index(rest, "\n"+frontmatterDelim)
	if end < 0 {
		return fmt.Errorf("unterminated frontmatter")
	}

	if err := yaml.Unmarshal([]byte(rest[:end]), out); err != nil {
		return err
	}
	*body = strings.TrimSpace(rest[end+len(frontmatterDelim)+1:])
	return nil
}
