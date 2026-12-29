package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// ModelInfo describes a model available from the provider.
type ModelInfo struct {
	ID string `json:"id"`
	// SupportsImages reports whether the model accepts image input.
	SupportsImages bool `json:"supportsImages"`
	// SupportsImageOutput reports whether the model generates images.
	SupportsImageOutput bool `json:"supportsImageOutput"`
}

// ModelSupportsImages reports whether model accepts image input. A model
// that is not listed by the provider does not support images.
func (p *Provider) ModelSupportsImages(ctx context.Context, model string) (bool, error) {
	models, err := p.ListModels(ctx)
	if err != nil {
		return false, err
	}
	for _, info := range models {
		if info.ID == model {
			return info.SupportsImages, nil
		}
	}
	return false, nil
}

// ListModels returns the models available from the provider.
func (p *Provider) ListModels(ctx context.Context) ([]ModelInfo, error) {
	if err := p.acquire(ctx); err != nil {
		return nil, err
	}
	defer p.release()

	req, err := p.newRequest(ctx, http.MethodGet, "/v1/models", nil)
	if err != nil {
		return nil, err
	}
	res, err := p.client.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("list models: %w", statusError(res))
	}

	var out struct {
		Data []struct {
			ID string `json:"id"`
			// Capabilities reports llama-swap-style capabilities; vision
			// marks image input.
			Capabilities *struct {
				Vision bool `json:"vision"`
			} `json:"capabilities"`
			Architecture *struct {
				InputModalities  []string `json:"input_modalities"`
				OutputModalities []string `json:"output_modalities"`
			} `json:"architecture"`
		} `json:"data"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("parse models response: %w", err)
	}

	models := make([]ModelInfo, 0, len(out.Data))
	for _, model := range out.Data {
		info := ModelInfo{ID: model.ID}
		if model.Capabilities != nil && model.Capabilities.Vision {
			info.SupportsImages = true
		}
		if model.Architecture != nil {
			for _, modality := range model.Architecture.InputModalities {
				if modality == "image" {
					info.SupportsImages = true
				}
			}
			for _, modality := range model.Architecture.OutputModalities {
				if modality == "image" {
					info.SupportsImageOutput = true
				}
			}
		}
		models = append(models, info)
	}
	return models, nil
}
