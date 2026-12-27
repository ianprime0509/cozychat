package chat

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/zendev-sh/goai"
)

// createImageTool is the tool the LLM calls to generate an image for a chat.
var createImageTool = goai.Tool{
	Name:        "create-image",
	Description: "Generate an image from a text prompt.",
	InputSchema: json.RawMessage(`{
		"type": "object",
		"properties": {
			"prompt": {
				"type": "string",
				"description": "The image to generate, described in detail."
			},
			"negative_prompt": {
				"type": "string",
				"description": "What to keep out of the image, described in detail."
			},
			"aspect_ratio": {
				"type": "string",
				"enum": ["1:1", "4:3", "3:4", "16:9", "9:16"],
				"description": "The shape of the image."
			}
		},
		"required": ["prompt", "aspect_ratio"]
	}`),
}

// createImageInput is the input of the create-image tool.
type createImageInput struct {
	Prompt         string `json:"prompt"`
	NegativePrompt string `json:"negative_prompt,omitempty"`
	AspectRatio    string `json:"aspect_ratio"`
}

// aspectSizes maps the aspect ratios the create-image tool accepts to the pixel
// dimensions they generate at: around one megapixel, rounded to multiples of 64.
var aspectSizes = map[string][2]int{
	"1:1":  {1024, 1024},
	"4:3":  {1152, 896},
	"3:4":  {896, 1152},
	"16:9": {1344, 768},
	"9:16": {768, 1344},
}

// parseCreateImageInput validates the input of a create-image tool call.
func parseCreateImageInput(raw json.RawMessage) (createImageInput, error) {
	var in createImageInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, fmt.Errorf("invalid create-image input: %w", err)
	}
	if strings.TrimSpace(in.Prompt) == "" {
		return in, fmt.Errorf("create-image: prompt is required")
	}
	if _, ok := aspectSizes[in.AspectRatio]; !ok {
		return in, fmt.Errorf("create-image: unknown aspect ratio %q", in.AspectRatio)
	}
	return in, nil
}

// runImageTool carries out a create-image tool call, returning the generated
// image as a data URL and the text sent back to the LLM as the tool result.
func (s *Service) runImageTool(ctx context.Context, model string, call ToolCall) (imageURL, output string, err error) {
	input, err := parseCreateImageInput(call.Input)
	if err != nil {
		return "", "", err
	}
	imageURL, err = s.generateImage(ctx, model, input)
	if err != nil {
		return "", "", err
	}
	return imageURL, "The image was generated successfully.", nil
}

// generateImage asks the API server to generate an image with the stable-
// diffusion.cpp txt2img endpoint and returns it as a data URL, taking a slot
// in the concurrency limit for the request. The model is sent along because
// the server routes on it.
func (s *Service) generateImage(ctx context.Context, model string, in createImageInput) (string, error) {
	size := aspectSizes[in.AspectRatio]
	body, err := json.Marshal(struct {
		Model          string `json:"model"`
		Prompt         string `json:"prompt"`
		NegativePrompt string `json:"negative_prompt,omitempty"`
		Width          int    `json:"width"`
		Height         int    `json:"height"`
	}{model, in.Prompt, in.NegativePrompt, size[0], size[1]})
	if err != nil {
		return "", err
	}

	if err := s.acquireSlot(ctx); err != nil {
		return "", err
	}
	defer s.releaseSlot()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.Provider.URL+"/sdapi/v1/txt2img", bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if s.cfg.Provider.Key != "" {
		req.Header.Set("Authorization", "Bearer "+s.cfg.Provider.Key)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return "", fmt.Errorf("generate image: %s", res.Status)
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