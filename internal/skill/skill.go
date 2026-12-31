// Package skill handles CozyChat skills: directories under
// $XDG_DATA_HOME/cozychat/skills, each containing a SKILL.md file with YAML
// frontmatter giving the skill's name and the conditions under which it
// applies.
package skill

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Skill is a skill available to the LLM.
type Skill struct {
	Name        string
	Description string

	dir string
}

// Load scans dir for skills, returning the valid ones sorted by name.
// A directory is a valid skill only if its SKILL.md has YAML frontmatter
// with a non-empty name matching the directory name and a non-empty
// description; other directories are ignored with a warning log. A missing
// dir yields no skills and no error.
func Load(dir string) ([]*Skill, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}

	var skills []*Skill
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skill, ok := load(filepath.Join(dir, entry.Name()), entry.Name())
		if ok {
			skills = append(skills, skill)
		}
	}
	return skills, nil
}

func load(dir, name string) (*Skill, bool) {
	data, err := os.ReadFile(filepath.Join(dir, "SKILL.md"))
	if err != nil {
		log.Printf("cozychat: ignoring skill %q: %v", name, err)
		return nil, false
	}
	var frontmatter struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
	}
	if err := parseFrontmatter(string(data), &frontmatter); err != nil {
		log.Printf("cozychat: ignoring skill %q: %v", name, err)
		return nil, false
	}
	if strings.TrimSpace(frontmatter.Name) == "" {
		log.Printf("cozychat: ignoring skill %q: SKILL.md frontmatter has no name", name)
		return nil, false
	}
	if frontmatter.Name != name {
		log.Printf("cozychat: ignoring skill %q: SKILL.md frontmatter name %q does not match directory name", name, frontmatter.Name)
		return nil, false
	}
	if strings.TrimSpace(frontmatter.Description) == "" {
		log.Printf("cozychat: ignoring skill %q: SKILL.md frontmatter has no description", name)
		return nil, false
	}
	return &Skill{
		Name:        frontmatter.Name,
		Description: strings.Join(strings.Fields(frontmatter.Description), " "),
		dir:         dir,
	}, true
}

const frontmatterDelim = "---"

// parseFrontmatter extracts the YAML frontmatter at the start of content
// into out, requiring the frontmatter to be present.
func parseFrontmatter(content string, out any) error {
	if !strings.HasPrefix(content, frontmatterDelim+"\n") {
		return fmt.Errorf("SKILL.md has no frontmatter")
	}
	rest := content[len(frontmatterDelim)+1:]
	end := strings.Index(rest, "\n"+frontmatterDelim)
	if end < 0 {
		return fmt.Errorf("unterminated frontmatter")
	}
	if err := yaml.Unmarshal([]byte(rest[:end]), out); err != nil {
		return fmt.Errorf("parse frontmatter: %w", err)
	}
	return nil
}

// ReadFile returns the contents of the file at path within the skill,
// defaulting to SKILL.md when path is empty. Paths that escape the skill
// directory, such as "../other", are rejected.
func (s *Skill) ReadFile(path string) (string, error) {
	if path == "" {
		path = "SKILL.md"
	}
	if filepath.IsAbs(path) {
		return "", fmt.Errorf("file path %q is absolute", path)
	}
	joined := filepath.Join(s.dir, path)
	rel, err := filepath.Rel(s.dir, joined)
	if err != nil {
		return "", fmt.Errorf("file path %q escapes skill directory: %w", path, err)
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("file path %q escapes skill directory", path)
	}
	data, err := os.ReadFile(joined)
	if err != nil {
		return "", err
	}
	return string(data), nil
}
