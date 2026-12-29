// Package config loads CozyChat's user configuration from
// $XDG_CONFIG_HOME/cozychat/config.yaml.
package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"go.yaml.in/yaml/v4"
)

// Config is the user configuration.
type Config struct {
	Provider Provider `yaml:"provider"`
}

// Provider describes the upstream model provider: the OpenAI-compatible
// chat completions and models endpoints under /v1, and the stable-diffusion.cpp
// txt2img endpoint under /sdapi/v1.
type Provider struct {
	// URL is the base URL of the provider, e.g. http://localhost:8080. A
	// trailing slash is optional.
	URL string `yaml:"url"`
	Key string `yaml:"key"`
	// DefaultModel is the model selected when starting a new chat. When unset,
	// a new chat has no model until one is selected.
	DefaultModel string `yaml:"default-model"`
	// DefaultImageModel is the image model selected when starting a new chat.
	// When unset, a new chat has no image model until one is selected.
	DefaultImageModel string `yaml:"default-image-model"`

	// MaxConcurrency is the maximum number of provider requests that may
	// execute at the same time, server-wide. Requests beyond the limit
	// wait for a slot to open. Must be at least 1; when unset, the
	// provider package applies its default.
	MaxConcurrency int `yaml:"max-concurrency"`
}

// Load reads the user configuration from $XDG_CONFIG_HOME/cozychat/config.yaml,
// requiring the provider.url setting. The provider.key, provider.default-model, and
// provider.default-image-model settings are optional: when absent, no API key is sent
// to the server and new chats start with no model selected.
func Load() (*Config, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, "cozychat", "config.yaml")

	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}

	var cfg Config
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	if cfg.Provider.URL == "" {
		return nil, fmt.Errorf("config: provider.url is required")
	}
	cfg.Provider.URL = strings.TrimRight(cfg.Provider.URL, "/")
	if cfg.Provider.MaxConcurrency < 0 {
		return nil, fmt.Errorf("config: provider.max-concurrency must be at least 1")
	}

	return &cfg, nil
}
