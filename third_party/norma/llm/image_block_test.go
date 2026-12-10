package llm

import (
	"encoding/json"
	"strings"
	"testing"
)

const testImageB64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8DwHwAFAAH/q842iQAAAABJRU5ErkJggg=="

func withImageMessages() []Message {
	return []Message{
		{Role: RoleUser, Content: []ContentBlock{
			TextBlock("inspect this captcha"),
			ImageBlock("image/png", testImageB64),
		}},
	}
}

func TestImageBlockWireShapes(t *testing.T) {
	// Anthropic: Message serializes verbatim.
	raw, err := json.Marshal(withImageMessages()[0])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var anthropic struct {
		Content []struct {
			Type   string `json:"type"`
			Source *struct {
				Type      string `json:"type"`
				MediaType string `json:"media_type"`
				Data      string `json:"data"`
			} `json:"source"`
		} `json:"content"`
	}
	if err := json.Unmarshal(raw, &anthropic); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	var sawAnthropicImage bool
	for _, c := range anthropic.Content {
		if c.Type == "image" && c.Source != nil && c.Source.Data == testImageB64 && c.Source.Type == "base64" {
			sawAnthropicImage = true
			if c.Source.MediaType != "image/png" {
				t.Fatalf("anthropic media_type=%q", c.Source.MediaType)
			}
		}
	}
	if !sawAnthropicImage {
		t.Fatalf("anthropic wire missing image block: %s", raw)
	}

	// OpenAI Chat Completions: content array with data URL.
	msgs := toOpenAIMessages("", withImageMessages())
	if len(msgs) != 1 || len(msgs[0].Parts) == 0 {
		t.Fatalf("openai parts not generated: %+v", msgs)
	}
	oaRaw, err := json.Marshal(msgs[0])
	if err != nil {
		t.Fatalf("openai marshal: %v", err)
	}
	var oaBody struct {
		Content []struct {
			Type     string `json:"type"`
			Text     string `json:"text"`
			ImageURL *struct {
				URL string `json:"url"`
			} `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(oaRaw, &oaBody); err != nil {
		t.Fatalf("openai content not an array (%v): %s", err, oaRaw)
	}
	var sawOAImage bool
	for _, c := range oaBody.Content {
		if c.Type == "image_url" && c.ImageURL != nil && strings.HasPrefix(c.ImageURL.URL, "data:image/png;base64,") {
			sawOAImage = true
		}
	}
	if !sawOAImage {
		t.Fatalf("openai wire missing image: %s", oaRaw)
	}

	// Responses API: input_image + string image_url.
	items := toResponsesInput(withImageMessages())
	if len(items) == 0 || len(items[0].Parts) == 0 {
		t.Fatalf("responses parts not generated: %+v", items)
	}
	orRaw, err := json.Marshal(items[0])
	if err != nil {
		t.Fatalf("responses marshal: %v", err)
	}
	var orBody struct {
		Content []struct {
			Type     string `json:"type"`
			ImageURL string `json:"image_url"`
		} `json:"content"`
	}
	if err := json.Unmarshal(orRaw, &orBody); err != nil {
		t.Fatalf("responses content not an array (%v): %s", err, orRaw)
	}
	var sawORImage bool
	for _, c := range orBody.Content {
		if c.Type == "input_image" && strings.HasPrefix(c.ImageURL, "data:image/png;base64,") {
			sawORImage = true
		}
	}
	if !sawORImage {
		t.Fatalf("responses wire missing image: %s", orRaw)
	}
}

func TestToolResultImagesPlacement(t *testing.T) {
	msgs := []Message{
		{Role: RoleAssistant, Content: []ContentBlock{{
			Type: BlockToolUse, ID: "toolu_1", Name: "screenshot", Input: json.RawMessage(`{}`),
		}}},
		{Role: RoleUser, Content: []ContentBlock{
			ToolResultWithImages("toolu_1", "captured", []ImageSource{{Type: "base64", MediaType: "image/png", Data: testImageB64}}, false),
		}},
	}

	raw, err := json.Marshal(msgs[1])
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"type":"image"`) || !strings.Contains(string(raw), `"tool_use_id":"toolu_1"`) {
		t.Fatalf("anthropic tool_result missing image: %s", raw)
	}

	out := toOpenAIMessages("", msgs)
	toolIdx, imageIdx := -1, -1
	for i, m := range out {
		if m.Role == "tool" {
			if len(m.Parts) != 0 {
				t.Fatalf("role:tool must not carry parts: %+v", m)
			}
			toolIdx = i
		}
		if m.Role == "user" && len(m.Parts) > 0 {
			imageIdx = i
		}
	}
	if toolIdx < 0 || imageIdx < 0 {
		t.Fatalf("openai missing tool+image messages: %+v", out)
	}
	if imageIdx != toolIdx+1 {
		t.Fatalf("image user message must follow role:tool (tool=%d image=%d)", toolIdx, imageIdx)
	}
}
