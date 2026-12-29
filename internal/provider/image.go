package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
)

// ImageRequest describes an image to generate.
type ImageRequest struct {
	Prompt         string
	NegativePrompt string
	Width          int
	Height         int
}

// GenerateImage generates an image with the stable-diffusion.cpp txt2img
// endpoint and returns it as a data URL. The model is sent along because
// the server routes on it.
func (p *Provider) GenerateImage(ctx context.Context, model string, req ImageRequest) (string, error) {
	body, err := json.Marshal(struct {
		Model          string `json:"model"`
		Prompt         string `json:"prompt"`
		NegativePrompt string `json:"negative_prompt,omitempty"`
		Width          int    `json:"width"`
		Height         int    `json:"height"`
	}{model, req.Prompt, req.NegativePrompt, req.Width, req.Height})
	if err != nil {
		return "", err
	}

	if err := p.acquire(ctx); err != nil {
		return "", err
	}
	defer p.release()

	r, err := p.newRequest(ctx, http.MethodPost, "/sdapi/v1/txt2img", body)
	if err != nil {
		return "", err
	}
	res, err := p.client.Do(r)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("generate image: %w", statusError(res))
	}

	var out struct {
		Images []string `json:"images"`
	}
	if err := json.NewDecoder(res.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("parse txt2img response: %w", err)
	}
	if len(out.Images) == 0 {
		return "", fmt.Errorf("txt2img returned no images")
	}
	return "data:image/png;base64," + out.Images[0], nil
}
