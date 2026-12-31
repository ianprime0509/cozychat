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

// readSkillTool is the tool the LLM calls to read the contents of a skill.
var readSkillTool = provider.Tool{
	Name:        "read-skill",
	Description: "Read the contents of a skill by name, returning the requested file's contents. The file defaults to SKILL.md and may be any other file within the skill's directory. Use it when a request matches a skill's description, before following the skill.",
	InputSchema: json.RawMessage(`{
		"type": "object",
		"properties": {
			"name": {
				"type": "string",
				"description": "The name of the skill to read."
			},
			"file": {
				"type": "string",
				"description": "The file within the skill to read, relative to the skill's root. Defaults to SKILL.md."
			}
		},
		"required": ["name"]
	}`),
}

// tools returns the tools offered to the LLM for a completion. read-skill is
// offered only when skills are available.
func (s *Service) tools() []provider.Tool {
	tools := []provider.Tool{createImageTool}
	if len(s.skills) > 0 {
		tools = append(tools, readSkillTool)
	}
	return tools
}

// readSkillInput is the input of the read-skill tool.
type readSkillInput struct {
	Name string `json:"name"`
	File string `json:"file,omitempty"`
}

// parseReadSkillInput validates the input of a read-skill tool call.
func parseReadSkillInput(raw json.RawMessage) (readSkillInput, error) {
	var in readSkillInput
	if err := json.Unmarshal(raw, &in); err != nil {
		return in, fmt.Errorf("invalid read-skill input: %w", err)
	}
	in.Name = strings.TrimSpace(in.Name)
	if in.Name == "" {
		return in, fmt.Errorf("read-skill: name is required")
	}
	return in, nil
}

// runTool carries out a tool call, returning any generated image as a data
// URL and the text sent back to the LLM as the tool result.
func (s *Service) runTool(ctx context.Context, model string, call ToolCall) (imageURL, output string, err error) {
	switch call.Name {
	case createImageTool.Name:
		return s.runImageTool(ctx, model, call)
	case readSkillTool.Name:
		input, err := parseReadSkillInput(call.Input)
		if err != nil {
			return "", "", err
		}
		sk, ok := s.skillByName[input.Name]
		if !ok {
			return "", "", fmt.Errorf("read-skill: unknown skill %q", input.Name)
		}
		contents, err := sk.ReadFile(input.File)
		if err != nil {
			return "", "", fmt.Errorf("read-skill: %w", err)
		}
		return "", contents, nil
	default:
		return "", "", fmt.Errorf("unknown tool %q", call.Name)
	}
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
