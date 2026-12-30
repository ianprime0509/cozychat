package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"ianjohnson.dev/cozychat/internal/provider"
)

// createImageTool is the tool the LLM calls to generate an image for a chat.
var createImageTool = provider.Tool{
	Name:        "create-image",
	Description: "Generate an image from a text prompt. The tool receives only the prompt you provide in this call: it has no knowledge of the conversation or of earlier images, so the prompt must be self-contained and include every name and detail needed to generate the image.",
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
	size := aspectSizes[input.AspectRatio]
	imageURL, err = s.provider.GenerateImage(ctx, model, provider.ImageRequest{
		Prompt:         input.Prompt,
		NegativePrompt: input.NegativePrompt,
		Width:          size[0],
		Height:         size[1],
	})
	if err != nil {
		return "", "", err
	}
	return imageURL, "The image was generated successfully.", nil
}
