package provider

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
)

// Role identifies the sender of a message.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// PartKind identifies the kind of content in a message part.
type PartKind string

const (
	PartText       PartKind = "text"
	PartImage      PartKind = "image"
	PartToolCall   PartKind = "tool_call"
	PartToolResult PartKind = "tool_result"
)

// Part is one piece of a message's content. Which fields apply depends on
// Kind: Text for PartText, ImageURL for PartImage, ToolCallID, ToolName
// and ToolInput for PartToolCall, and ToolCallID and ToolOutput for
// PartToolResult. A tool message may carry PartImage parts alongside its
// PartToolResult, sending the image to the model as part of the tool
// result; llama.cpp accepts a content array for tool messages, where the
// standard chat completions API allows only a string.
type Part struct {
	Kind       PartKind
	Text       string
	ImageURL   string
	ToolCallID string
	ToolName   string
	ToolInput  json.RawMessage
	ToolOutput string
}

// Message is a single message in a chat completion request. Reasoning
// carries the reasoning an assistant message produced, sent back as
// reasoning_content when preserving reasoning; it is empty for other
// messages and for assistant messages whose reasoning is not preserved.
type Message struct {
	Role      Role
	Content   []Part
	Reasoning string
}

// Tool is a function the model may call.
type Tool struct {
	Name        string
	Description string
	InputSchema json.RawMessage
}

// ChunkType identifies the kind of a streaming chunk.
type ChunkType string

const (
	ChunkText      ChunkType = "text"
	ChunkReasoning ChunkType = "reasoning"
	ChunkToolCall  ChunkType = "tool_call"
)

// Chunk is a single piece of a streamed completion: a text or reasoning
// delta, or a complete tool call. ToolCallID, ToolName and ToolInput are
// set only for ChunkToolCall chunks.
type Chunk struct {
	Type       ChunkType
	Text       string
	ToolCallID string
	ToolName   string
	ToolInput  json.RawMessage
}

// Stream sends a streaming chat completion request for model and delivers
// each chunk to onChunk as it arrives. onChunk reports whether to keep
// reading by returning false to stop early. Stream returns the error that
// ended the request, or nil if the stream completed cleanly or onChunk
// stopped it early. A tool call is delivered only once its arguments
// have been fully received, in index order.
func (p *Provider) Stream(ctx context.Context, model string, messages []Message, tools []Tool, toolChoice string, onChunk func(Chunk) bool) error {
	if err := p.acquire(ctx); err != nil {
		return err
	}
	defer p.release()

	body, err := json.Marshal(chatRequest{
		Model:      model,
		Messages:   marshalMessages(messages),
		Tools:      marshalTools(tools),
		ToolChoice: marshalToolChoice(toolChoice),
		Stream:     true,
		StreamOpts: &streamOptions{IncludeUsage: true},
	})
	if err != nil {
		return err
	}
	req, err := p.newRequest(ctx, http.MethodPost, "/v1/chat/completions", body)
	if err != nil {
		return err
	}
	res, err := p.client.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return statusError(res)
	}
	return parseStream(res.Body, onChunk)
}

type chatRequest struct {
	Model      string          `json:"model"`
	Messages   []wireMessage   `json:"messages"`
	Tools      []wireTool      `json:"tools,omitempty"`
	ToolChoice json.RawMessage `json:"tool_choice,omitempty"`
	Stream     bool            `json:"stream"`
	StreamOpts *streamOptions  `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type wireTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string          `json:"name"`
		Description string          `json:"description"`
		Parameters  json.RawMessage `json:"parameters,omitempty"`
		Strict      bool            `json:"strict"`
	} `json:"function"`
}

func marshalTools(tools []Tool) []wireTool {
	if len(tools) == 0 {
		return nil
	}
	wire := make([]wireTool, len(tools))
	for i, tool := range tools {
		wire[i].Type = "function"
		wire[i].Function.Name = tool.Name
		wire[i].Function.Description = tool.Description
		wire[i].Function.Parameters = tool.InputSchema
	}
	return wire
}

func marshalToolChoice(toolChoice string) json.RawMessage {
	if toolChoice == "" {
		return nil
	}
	switch toolChoice {
	case "auto", "none", "required":
		data, _ := json.Marshal(toolChoice)
		return data
	}
	name, _ := json.Marshal(toolChoice)
	return json.RawMessage(`{"type":"function","function":{"name":` + string(name) + `}}`)
}

type wireMessage struct {
	Role             Role           `json:"role"`
	Content          any            `json:"content,omitempty"`
	ToolCallID       string         `json:"tool_call_id,omitempty"`
	ToolCalls        []wireToolCall `json:"tool_calls,omitempty"`
	ReasoningContent string         `json:"reasoning_content,omitempty"`
}

type wireToolCall struct {
	ID       string       `json:"id"`
	Type     string       `json:"type"`
	Function wireFunction `json:"function"`
}

type wireFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type contentPart struct {
	Type     string    `json:"type"`
	Text     string    `json:"text,omitempty"`
	ImageURL *imageURL `json:"image_url,omitempty"`
}

type imageURL struct {
	URL string `json:"url"`
}

func marshalMessages(messages []Message) []wireMessage {
	wire := make([]wireMessage, 0, len(messages))
	for _, message := range messages {
		wire = append(wire, marshalMessage(message))
	}
	return wire
}

func marshalMessage(message Message) wireMessage {
	wire := wireMessage{Role: message.Role}
	if message.Role == RoleAssistant {
		wire.ReasoningContent = message.Reasoning
	}
	if message.Role == RoleTool {
		var output, toolCallID string
		var images []string
		for _, part := range message.Content {
			switch part.Kind {
			case PartToolResult:
				if toolCallID == "" {
					output, toolCallID = part.ToolOutput, part.ToolCallID
				}
			case PartImage:
				images = append(images, part.ImageURL)
			}
		}
		wire.ToolCallID = toolCallID
		if len(images) == 0 {
			wire.Content = output
			return wire
		}
		parts := make([]contentPart, 0, len(images)+1)
		if output != "" {
			parts = append(parts, contentPart{Type: "text", Text: output})
		}
		for _, image := range images {
			parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{URL: image}})
		}
		wire.Content = parts
		return wire
	}
	if message.Role == RoleUser && hasImage(message) {
		var parts []contentPart
		for _, part := range message.Content {
			switch part.Kind {
			case PartText:
				if part.Text != "" {
					parts = append(parts, contentPart{Type: "text", Text: part.Text})
				}
			case PartImage:
				parts = append(parts, contentPart{Type: "image_url", ImageURL: &imageURL{URL: part.ImageURL}})
			}
		}
		wire.Content = parts
		return wire
	}
	var textParts []string
	for _, part := range message.Content {
		switch part.Kind {
		case PartText:
			textParts = append(textParts, part.Text)
		case PartToolCall:
			wire.ToolCalls = append(wire.ToolCalls, wireToolCall{
				ID:       part.ToolCallID,
				Type:     "function",
				Function: wireFunction{Name: part.ToolName, Arguments: string(part.ToolInput)},
			})
		}
	}
	if len(textParts) > 0 {
		wire.Content = strings.Join(textParts, "\n")
	}
	return wire
}

func hasImage(message Message) bool {
	for _, part := range message.Content {
		if part.Kind == PartImage {
			return true
		}
	}
	return false
}

type streamResponse struct {
	Choices []struct {
		Delta struct {
			Content          json.RawMessage `json:"content,omitempty"`
			ReasoningContent string          `json:"reasoning_content,omitempty"`
			Reasoning        string          `json:"reasoning,omitempty"`
			ToolCalls        []struct {
				Index    int    `json:"index"`
				ID       string `json:"id,omitempty"`
				Function struct {
					Name      string `json:"name,omitempty"`
					Arguments string `json:"arguments,omitempty"`
				} `json:"function,omitempty"`
			} `json:"tool_calls,omitempty"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason,omitempty"`
	} `json:"choices"`
}

type activeToolCall struct {
	id   string
	name string
	args strings.Builder
}

// parseStream reads SSE chat completion chunks from body, delivering text,
// reasoning and completed tool calls to onChunk. It returns nil if
// onChunk stops it early.
func parseStream(body io.Reader, onChunk func(Chunk) bool) error {
	active := map[int]*activeToolCall{}

	flush := func() (stopped bool) {
		indices := make([]int, 0, len(active))
		for idx := range active {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		for _, idx := range indices {
			call := active[idx]
			if call.id == "" || call.name == "" {
				continue
			}
			delete(active, idx)
			if !onChunk(Chunk{Type: ChunkToolCall, ToolCallID: call.id, ToolName: call.name, ToolInput: json.RawMessage(call.args.String())}) {
				return true
			}
		}
		return false
	}

	scanner := bufio.NewReader(body)
	for {
		line, err := scanner.ReadString('\n')
		if line != "" {
			if data, ok := strings.CutPrefix(strings.TrimRight(line, "\r\n"), "data:"); ok {
				data = strings.TrimPrefix(data, " ")
				if data != "[DONE]" {
					if stop, streamErr := handleData(data, active, onChunk, flush); streamErr != nil {
						return streamErr
					} else if stop {
						return nil
					}
				}
			}
		}
		if err != nil {
			if err == io.EOF {
				if flush() {
					return nil
				}
				return nil
			}
			return fmt.Errorf("reading stream: %w", err)
		}
	}
}

// handleData processes one SSE data payload, returning whether the stream
// should stop and any stream error. It flushes pending tool calls when a
// finish_reason of tool_calls arrives.
func handleData(data string, active map[int]*activeToolCall, onChunk func(Chunk) bool, flush func() bool) (bool, error) {
	if msg := errorMessage([]byte(data)); msg != "" {
		return false, fmt.Errorf("%s", msg)
	}
	var resp streamResponse
	if err := json.Unmarshal([]byte(data), &resp); err != nil {
		return false, nil
	}
	if len(resp.Choices) == 0 {
		return false, nil
	}
	delta := resp.Choices[0].Delta
	if delta.ReasoningContent != "" {
		if !onChunk(Chunk{Type: ChunkReasoning, Text: delta.ReasoningContent}) {
			return true, nil
		}
	} else if delta.Reasoning != "" {
		if !onChunk(Chunk{Type: ChunkReasoning, Text: delta.Reasoning}) {
			return true, nil
		}
	}
	if text := extractText(delta.Content); text != "" {
		if !onChunk(Chunk{Type: ChunkText, Text: text}) {
			return true, nil
		}
	}
	for _, tc := range delta.ToolCalls {
		call := active[tc.Index]
		if call == nil {
			call = &activeToolCall{}
			active[tc.Index] = call
		}
		if tc.ID != "" && call.id == "" {
			call.id = tc.ID
		} else if call.id == "" && tc.Function.Name != "" {
			call.id = newToolCallID()
		}
		if tc.Function.Name != "" {
			call.name = tc.Function.Name
		}
		call.args.WriteString(tc.Function.Arguments)
	}
	if resp.Choices[0].FinishReason == "tool_calls" {
		if flush() {
			return true, nil
		}
	}
	return false, nil
}

func extractText(raw json.RawMessage) string {
	if len(raw) == 0 {
		return ""
	}
	var s string
	if err := json.Unmarshal(raw, &s); err == nil {
		return s
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if err := json.Unmarshal(raw, &parts); err != nil {
		return ""
	}
	var b strings.Builder
	for _, part := range parts {
		if part.Type == "text" && part.Text != "" {
			b.WriteString(part.Text)
		}
	}
	return b.String()
}

func newToolCallID() string {
	data := make([]byte, 12)
	_, _ = rand.Read(data)
	return "call_" + hex.EncodeToString(data)
}
