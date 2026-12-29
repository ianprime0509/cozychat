// Package provider talks to the upstream model provider, a llama-swap
// backend serving an OpenAI-compatible chat completions and models API
// under /v1 and stable-diffusion.cpp's txt2img endpoint under /sdapi/v1.
//
// All requests go through a single Provider instance, which limits the
// number of requests in flight at a time to provider.max-concurrency.
package provider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"ianjohnson.dev/cozychat/internal/config"
)

// DefaultMaxConcurrency is the concurrency limit used when
// provider.max-concurrency is unset.
const DefaultMaxConcurrency = 10

// Provider is a client for the upstream model provider. It is safe for
// concurrent use.
type Provider struct {
	baseURL string
	key     string
	client  *http.Client
	slots   chan struct{}
}

// New creates a Provider for the provider configuration in cfg, applying
// DefaultMaxConcurrency when its max-concurrency setting is unset.
func New(cfg config.Provider) *Provider {
	limit := cfg.MaxConcurrency
	if limit <= 0 {
		limit = DefaultMaxConcurrency
	}
	return &Provider{
		baseURL: strings.TrimRight(cfg.URL, "/"),
		key:     cfg.Key,
		client:  http.DefaultClient,
		slots:   make(chan struct{}, limit),
	}
}

// acquire takes a slot in the concurrency limit, blocking until one is free
// or ctx is cancelled.
func (p *Provider) acquire(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}
	select {
	case p.slots <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (p *Provider) release() { <-p.slots }

// newRequest builds a request for path under the provider's base URL,
// sending the API key when one is configured. A non-nil body is sent as
// JSON.
func (p *Provider) newRequest(ctx context.Context, method, path string, body []byte) (*http.Request, error) {
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, p.baseURL+path, reader)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if p.key != "" {
		req.Header.Set("Authorization", "Bearer "+p.key)
	}
	return req, nil
}

// statusError reports a non-200 response, preferring the error message
// the server sent in an {"error": {"message": ...}} or similar body over
// the response status.
func statusError(res *http.Response) error {
	body, _ := io.ReadAll(res.Body)
	if msg := errorMessage(body); msg != "" {
		return errors.New(msg)
	}
	return fmt.Errorf("%s", res.Status)
}

func errorMessage(body []byte) string {
	var obj map[string]any
	if err := json.Unmarshal(body, &obj); err != nil {
		return ""
	}
	if errObj, ok := obj["error"].(map[string]any); ok {
		if msg, ok := errObj["message"].(string); ok && msg != "" {
			return msg
		}
	}
	if msg, ok := obj["message"].(string); ok && msg != "" {
		return msg
	}
	if msg, ok := obj["error"].(string); ok && msg != "" {
		return msg
	}
	return ""
}
