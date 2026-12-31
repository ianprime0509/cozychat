package skill

import (
	"os"
	"path/filepath"
	"testing"
)

func writeSkill(t *testing.T, dir, name, content string) {
	t.Helper()
	skillDir := filepath.Join(dir, name)
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "good", "---\nname: good\ndescription: Does good things.\n---\n\nBody.\n")
	writeSkill(t, dir, "mismatch", "---\nname: other\ndescription: Does things.\n---\n")
	writeSkill(t, dir, "nodesc", "---\nname: nodesc\n---\n")
	writeSkill(t, dir, "noname", "---\ndescription: Does things.\n---\n")
	writeSkill(t, dir, "no-frontmatter", "Just a body.\n")
	writeSkill(t, dir, "bad-yaml", "---\nname: [unclosed\n---\n")
	if err := os.MkdirAll(filepath.Join(dir, "missing"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "stray.md"), []byte("not a skill"), 0o644); err != nil {
		t.Fatal(err)
	}

	skills, err := Load(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(skills) != 1 || skills[0].Name != "good" || skills[0].Description != "Does good things." {
		t.Errorf("skills: %+v, want only the good skill", skills)
	}
}

func TestLoadMissingDir(t *testing.T) {
	skills, err := Load(filepath.Join(t.TempDir(), "nope"))
	if err != nil || skills != nil {
		t.Errorf("Load(missing): skills=%v err=%v, want nil, nil", skills, err)
	}
}

func TestReadFile(t *testing.T) {
	dir := t.TempDir()
	writeSkill(t, dir, "good", "---\nname: good\ndescription: Does good things.\n---\n\nBody.\n")
	if err := os.WriteFile(filepath.Join(dir, "good", "ref.md"), []byte("reference"), 0o644); err != nil {
		t.Fatal(err)
	}
	skills, err := Load(dir)
	if err != nil || len(skills) != 1 {
		t.Fatalf("Load: skills=%v err=%v", skills, err)
	}
	skill := skills[0]

	got, err := skill.ReadFile("")
	if err != nil || got != "---\nname: good\ndescription: Does good things.\n---\n\nBody.\n" {
		t.Errorf("ReadFile(%q): got %q, err %v", "", got, err)
	}
	got, err = skill.ReadFile("ref.md")
	if err != nil || got != "reference" {
		t.Errorf("ReadFile(ref.md): got %q, err %v", got, err)
	}
	for _, path := range []string{"../other", "../../other-file", "sub/../../other", "/etc/passwd", "missing.md"} {
		if _, err := skill.ReadFile(path); err == nil {
			t.Errorf("ReadFile(%q): got no error, want one", path)
		}
	}
}
