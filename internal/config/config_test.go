package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestDefaultModelOptional covers a config that leaves provider.default-model unset:
// it loads, and new chats then start with no model selected.
func TestDefaultModelOptional(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	path := filepath.Join(dir, "cozychat", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("provider:\n  url: http://localhost:1234/v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.DefaultModel != nil {
		t.Errorf("default model: got %+v, want none", cfg.Provider.DefaultModel)
	}
	if cfg.Provider.DefaultImageModel != "" {
		t.Errorf("default image model: got %q, want none", cfg.Provider.DefaultImageModel)
	}
}

// TestURLTrailingSlash covers provider.url with a trailing slash: the slash is
// trimmed, so endpoints built on the url don't double it.
func TestURLTrailingSlash(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", dir)

	path := filepath.Join(dir, "cozychat", "config.yaml")
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("provider:\n  url: http://localhost:1234///\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Provider.URL != "http://localhost:1234" {
		t.Errorf("url: got %q, want %q", cfg.Provider.URL, "http://localhost:1234")
	}
}

// TestDefaultModelForms covers provider.default-model as a string and as an
// object: both forms load, preserve-reasoning defaults to true, and an
// object without an id is rejected.
func TestDefaultModelForms(t *testing.T) {
	for _, tc := range []struct {
		name         string
		yaml         string
		wantID       string
		wantPreserve bool
		err          bool
	}{
		{name: "string", yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model: test/model\n", wantID: "test/model", wantPreserve: true},
		{name: "object omitted preserve", yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model:\n    id: test/model\n", wantID: "test/model", wantPreserve: true},
		{name: "object preserve true", yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model:\n    id: test/model\n    preserve-reasoning: true\n", wantID: "test/model", wantPreserve: true},
		{name: "object preserve false", yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model:\n    id: test/model\n    preserve-reasoning: false\n", wantID: "test/model", wantPreserve: false},
		{name: "object missing id", yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model:\n    preserve-reasoning: false\n", err: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", dir)
			path := filepath.Join(dir, "cozychat", "config.yaml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}
			cfg, err := Load()
			if tc.err {
				if err == nil {
					t.Fatal("config loaded")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.DefaultModel == nil || cfg.Provider.DefaultModel.ID != tc.wantID || cfg.Provider.DefaultModel.PreserveReasoning != tc.wantPreserve {
				t.Errorf("default model: got %+v, want id %q preserve %v", cfg.Provider.DefaultModel, tc.wantID, tc.wantPreserve)
			}
		})
	}
}

// TestMaxConcurrency covers provider.max-concurrency: a config that sets it
// gets that value, one that leaves it unset leaves it unset for the provider
// package to default, and one that sets it out of range is rejected.
func TestMaxConcurrency(t *testing.T) {
	for _, tc := range []struct {
		name string
		yaml string
		want int
		err  bool
	}{
		{
			name: "default",
			yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model: test/model\n",
			want: 0,
		},
		{
			name: "set",
			yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model: test/model\n  max-concurrency: 3\n",
			want: 3,
		},
		{
			name: "negative",
			yaml: "provider:\n  url: http://localhost:1234/v1\n  default-model: test/model\n  max-concurrency: -1\n",
			err:  true,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("XDG_CONFIG_HOME", dir)

			path := filepath.Join(dir, "cozychat", "config.yaml")
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(path, []byte(tc.yaml), 0o644); err != nil {
				t.Fatal(err)
			}

			cfg, err := Load()
			if tc.err {
				if err == nil {
					t.Fatal("config with an invalid limit loaded")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Provider.MaxConcurrency != tc.want {
				t.Errorf("max concurrency: got %d, want %d", cfg.Provider.MaxConcurrency, tc.want)
			}
		})
	}
}
