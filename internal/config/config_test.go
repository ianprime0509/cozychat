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
	if cfg.Provider.DefaultModel != "" {
		t.Errorf("default model: got %q, want none", cfg.Provider.DefaultModel)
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
