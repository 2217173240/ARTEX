package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"iter"
	"net/http"
	"strings"
	"unicode/utf8"
)

type openaiProvider struct{ cfg Config }

type oaMessage struct {
	Role             string       `json:"role"`
	Content          string       `json:"content"` // empty tool results still require this field
	ReasoningContent string       `json:"reasoning_content,omitempty"`
	ToolCalls        []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`

	// Parts carries multimodal content (images). When set, Content is emitted as
	// an array of parts instead of a bare string. See MarshalJSON.
	Parts []oaContentPart `json:"-"`
}

// oaPlainMessage matches oaMessage's string-content wire format without a
// MarshalJSON method, avoiding per-message reflection/buffer overhead on
// text-only histories (zero images).
type oaPlainMessage struct {
	Role             string       `json:"role"`
	Content          string       `json:"content"`
	ReasoningContent string       `json:"reasoning_content,omitempty"`
	ToolCalls        []oaToolCall `json:"tool_calls,omitempty"`
	ToolCallID       string       `json:"tool_call_id,omitempty"`
}

type oaPlainReq struct {
	Model               string           `json:"model"`
	Messages            []oaPlainMessage `json:"messages"`
	Tools               []oaTool         `json:"tools,omitempty"`
	MaxTokens           int              `json:"max_tokens,omitempty"`
	MaxCompletionTokens int              `json:"max_completion_tokens,omitempty"`
	Temperature         *float64         `json:"temperature,omitempty"`
	Stop                []string         `json:"stop,omitempty"`
	Thinking            *oaThinking      `json:"thinking,omitempty"`
	ReasoningEffort     string           `json:"reasoning_effort,omitempty"`
	Stream              bool             `json:"stream"`
	StreamOptions       *oaStreamOpts    `json:"stream_options,omitempty"`
}

func hasOpenAIImageParts(msgs []oaMessage) bool {
	for i := range msgs {
		if len(msgs[i].Parts) > 0 {
			return true
		}
	}
	return false
}

func toOpenAIPlainMessages(msgs []oaMessage) []oaPlainMessage {
	plain := make([]oaPlainMessage, len(msgs))
	for i, m := range msgs {
		plain[i] = oaPlainMessage{
			Role:             m.Role,
			Content:          m.Content,
			ReasoningContent: m.ReasoningContent,
			ToolCalls:        m.ToolCalls,
			ToolCallID:       m.ToolCallID,
		}
	}
	return plain
}

// oaContentPart is one element of a multimodal content array.
type oaContentPart struct {
	Type     string      `json:"type"` // "text" | "image_url"
	Text     string      `json:"text,omitempty"`
	ImageURL *oaImageURL `json:"image_url,omitempty"`
}

type oaImageURL struct {
	URL string `json:"url"`
}

// MarshalJSON picks the content shape per message: parts array when images are
// present, plain string otherwise (preserving empty "" content for role:tool).
func (m oaMessage) MarshalJSON() ([]byte, error) {
	if len(m.Parts) == 0 {
		type wireStr struct {
			Role             string       `json:"role"`
			Content          string       `json:"content"`
			ReasoningContent string       `json:"reasoning_content,omitempty"`
			ToolCalls        []oaToolCall `json:"tool_calls,omitempty"`
			ToolCallID       string       `json:"tool_call_id,omitempty"`
		}
		return json.Marshal(wireStr{
			Role:             m.Role,
			Content:          m.Content,
			ReasoningContent: m.ReasoningContent,
			ToolCalls:        m.ToolCalls,
			ToolCallID:       m.ToolCallID,
		})
	}
	type wireParts struct {
		Role             string          `json:"role"`
		Content          []oaContentPart `json:"content"`
		ReasoningContent string          `json:"reasoning_content,omitempty"`
		ToolCalls        []oaToolCall    `json:"tool_calls,omitempty"`
		ToolCallID       string          `json:"tool_call_id,omitempty"`
	}
	parts := make([]oaContentPart, 0, len(m.Parts)+1)
	if m.Content != "" {
		parts = append(parts, oaContentPart{Type: "text", Text: m.Content})
	}
	parts = append(parts, m.Parts...)
	return json.Marshal(wireParts{
		Role:             m.Role,
		Content:          parts,
		ReasoningContent: m.ReasoningContent,
		ToolCalls:        m.ToolCalls,
		ToolCallID:       m.ToolCallID,
	})
}

type oaToolCall struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Index    int    `json:"index,omitempty"`
	Function struct {
		Name      string `json:"name"`
		Arguments string `json:"arguments"`
	} `json:"function"`
	ExtraContent *oaToolExtraContent `json:"extra_content,omitempty"`
}

type oaToolExtraContent struct {
	Google struct {
		ThoughtSignature string `json:"thought_signature,omitempty"`
	} `json:"google"`
}

type oaTool struct {
	Type     string `json:"type"`
	Function struct {
		Name        string         `json:"name"`
		Description string         `json:"description"`
		Parameters  map[string]any `json:"parameters"`
	} `json:"function"`
}

type oaThinking struct {
	Type string `json:"type"`
}

type oaReq struct {
	Model    string      `json:"model"`
	Messages []oaMessage `json:"messages"`
	Tools    []oaTool    `json:"tools,omitempty"`
	// MaxTokens and MaxCompletionTokens are mutually exclusive: buildBody fills
	// exactly one of them per Config.MaxTokensField, and omitempty drops the
	// other. Sending both would make OpenAI reject the request.
	MaxTokens           int           `json:"max_tokens,omitempty"`
	MaxCompletionTokens int           `json:"max_completion_tokens,omitempty"`
	Temperature         *float64      `json:"temperature,omitempty"`
	Stop                []string      `json:"stop,omitempty"`
	Thinking            *oaThinking   `json:"thinking,omitempty"`
	ReasoningEffort     string        `json:"reasoning_effort,omitempty"`
	Stream              bool          `json:"stream"`
	StreamOptions       *oaStreamOpts `json:"stream_options,omitempty"`
}

type oaStreamOpts struct {
	IncludeUsage bool `json:"include_usage"`
}

// toOpenAIMessages flattens the unified model into OpenAI's role-based format:
// assistant tool_use → tool_calls; user-embedded tool_result → standalone
// role:tool messages; system prompt → leading system message (FR-03.6).
func toOpenAIMessages(system string, msgs []Message) []oaMessage {
	out := make([]oaMessage, 0, len(msgs))
	if system != "" {
		out = append(out, oaMessage{Role: "system", Content: system})
	}
	for _, m := range msgs {
		switch m.Role {
		case RoleAssistant:
			om := oaMessage{Role: "assistant"}
			var text strings.Builder
			var reasoning strings.Builder
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					text.WriteString(b.Text)
				case BlockThinking:
					// DeepSeek-style thinking mode requires the previous turn's
					// reasoning_content to be passed back verbatim; dropping it
					// makes the API reject the request with a 400. Thinking text
					// lives in b.Thinking (not b.Text) — see ContentBlock.
					reasoning.WriteString(b.Thinking)
				case BlockToolUse:
					tc := oaToolCall{ID: b.ID, Type: "function"}
					tc.Function.Name = b.Name
					tc.Function.Arguments = string(b.Input)
					if b.ThoughtSignature != "" {
						tc.ExtraContent = &oaToolExtraContent{}
						tc.ExtraContent.Google.ThoughtSignature = b.ThoughtSignature
					}
					if tc.Function.Arguments == "" {
						tc.Function.Arguments = "{}"
					}
					om.ToolCalls = append(om.ToolCalls, tc)
				}
			}
			om.Content = text.String()
			if s := reasoning.String(); s != "" {
				om.ReasoningContent = s
			}
			// OpenAI requires every assistant message to carry content or
			// tool_calls; Content's omitempty would otherwise serialize a
			// content-less turn to a bare {"role":"assistant"} and the API 400s
			// with "content or tool_calls must be set". Rather than drop such a
			// turn, keep it with a minimal placeholder: a thinking-only turn must
			// stay so its reasoning_content is passed back (DeepSeek-style
			// thinking mode requires it), and keeping the assistant turn also
			// preserves user/assistant alternation for gateways that enforce it
			// (dropping it would leave two adjacent user messages).
			if om.Content == "" && len(om.ToolCalls) == 0 {
				om.Content = "…"
			}
			out = append(out, om)
		case RoleUser:
			var text strings.Builder
			var toolMsgs []oaMessage
			var parts []oaContentPart
			for _, b := range m.Content {
				switch b.Type {
				case BlockText:
					text.WriteString(b.Text)
				case BlockImage:
					if p := oaImagePart(b); p != nil {
						parts = append(parts, *p)
					}
				case BlockToolResult:
					toolMsgs = append(toolMsgs, oaMessage{Role: "tool", ToolCallID: b.ToolUseID, Content: flattenText(b.Content)})
					// Images inside a tool_result cannot ride on role:tool (its content
					// must be a string); emit them as a following user message.
					for _, c := range b.Content {
						if c.Type != BlockImage {
							continue
						}
						if p := oaImagePart(c); p != nil {
							parts = append(parts, *p)
						}
					}
				}
			}
			out = append(out, toolMsgs...)
			if s := text.String(); s != "" || len(parts) > 0 {
				out = append(out, oaMessage{Role: "user", Content: s, Parts: parts})
			}
		}
	}
	return out
}

// reasoningElidedPlaceholder stands in for a thinking turn's reasoning_content
// when it was lost upstream (context compaction) yet the turn still replays
// tool_calls. Sending a minimal non-empty value keeps the request valid for
// providers that only require the field to be present; the real content is
// preserved by the compaction layer, so this path is a last resort.
const reasoningElidedPlaceholder = "(reasoning elided by context compaction)"

// sanitizeOpenAIMessages enforces, at the provider boundary, the two structural
// invariants OpenAI-compatible endpoints validate — regardless of what produced
// req.Messages (noa compaction, the built-in compactor, or a host that assembled
// them directly):
//
//   - Every assistant tool_call is answered in the immediately following run of
//     role:tool messages, and each result answers one call exactly once. A half-pair in
//     either direction is a 400 ("tool_calls must be followed by tool messages"
//     / an unexpected tool message).
//   - In thinking mode, an assistant message replaying tool_calls carries
//     reasoning_content. If a gap slips through despite the upstream repair, a
//     minimal placeholder is sent rather than letting a strict provider reject
//     the bare tool_calls turn.
//
// It is a defensive backstop, not the primary repair: the fixes that keep the
// real content whole upstream should mean the placeholder path never runs. The
// input messages and their tool-call slices are preserved; repairs affect only
// the outgoing copy.
func sanitizeOpenAIMessages(msgs []oaMessage, thinking bool) []oaMessage {
	// Only contiguous tool messages after this assistant can answer its calls.
	// A result beyond another user/assistant turn (or in an earlier exchange)
	// does not make a call valid, even when the ID occurs elsewhere in history.
	var acceptedResults map[int]bool
	var pending, answered map[string]bool
	var outMsgs []oaMessage
	cloneMsgs := func() {
		if outMsgs == nil {
			outMsgs = append([]oaMessage(nil), msgs...)
		}
	}
	hasUnacceptedTool := false
	acceptedCount := 0
	totalTools := 0
	for _, m := range msgs {
		if m.Role == "tool" {
			totalTools++
		}
	}
	for i := range msgs {
		if msgs[i].Role != "assistant" || len(msgs[i].ToolCalls) == 0 {
			continue
		}
		tcs := msgs[i].ToolCalls
		var keptCount int
		if len(tcs) == 1 {
			// Common single-call fast path: zero map allocations.
			id := tcs[0].ID
			matched := false
			if id != "" {
				for j := i + 1; j < len(msgs) && msgs[j].Role == "tool"; j++ {
					if msgs[j].ToolCallID == id {
						if acceptedResults == nil {
							acceptedResults = make(map[int]bool, totalTools)
						}
						if !acceptedResults[j] {
							acceptedResults[j] = true
							acceptedCount++
						}
						matched = true
						break
					}
				}
			}
			if matched {
				keptCount = 1
			} else {
				cloneMsgs()
				outMsgs[i].ToolCalls = nil
				keptCount = 0
			}
		} else {
			if pending == nil {
				pending = make(map[string]bool, len(tcs))
				answered = make(map[string]bool, len(tcs))
			} else {
				clear(pending)
				clear(answered)
			}
			for _, tc := range tcs {
				if tc.ID != "" {
					pending[tc.ID] = true
				}
			}
			for j := i + 1; j < len(msgs) && msgs[j].Role == "tool"; j++ {
				id := msgs[j].ToolCallID
				if pending[id] {
					answered[id] = true
					if acceptedResults == nil {
						acceptedResults = make(map[int]bool, totalTools)
					}
					if !acceptedResults[j] {
						acceptedResults[j] = true
						acceptedCount++
					}
					delete(pending, id)
				}
			}
			if len(answered) == len(tcs) {
				// All distinct IDs answered; keep slice as-is (no duplicate IDs).
				keptCount = len(tcs)
			} else {
				kept := make([]oaToolCall, 0, len(answered))
				for _, tc := range tcs {
					if answered[tc.ID] {
						kept = append(kept, tc)
						delete(answered, tc.ID)
					}
				}
				cloneMsgs()
				outMsgs[i].ToolCalls = kept
				keptCount = len(kept)
			}
		}
		if thinking && keptCount > 0 && msgs[i].ReasoningContent == "" {
			cloneMsgs()
			outMsgs[i].ReasoningContent = reasoningElidedPlaceholder
		}
		// An assistant message must carry content or tool_calls; a turn emptied by
		// the drop above would serialize to a bare {"role":"assistant"} and 400.
		if msgs[i].Content == "" && keptCount == 0 {
			cloneMsgs()
			outMsgs[i].Content = "…"
		}
	}
	hasUnacceptedTool = acceptedCount < totalTools
	if !hasUnacceptedTool {
		if outMsgs != nil {
			return outMsgs
		}
		return msgs
	}
	src := msgs
	if outMsgs != nil {
		src = outMsgs
	}
	// Drop orphaned, out-of-order, duplicate and empty-ID results.
	out := make([]oaMessage, 0, len(src)-(totalTools-acceptedCount))
	for i, m := range src {
		if m.Role == "tool" && !acceptedResults[i] {
			continue
		}
		out = append(out, m)
	}
	return out
}

// oaImagePart converts a neutral image block into an OpenAI content part.
// Base64 payloads become data: URLs; URL sources pass through only when Type=="url".
func oaImagePart(b ContentBlock) *oaContentPart {
	if b.Type != BlockImage || b.Source == nil {
		return nil
	}
	u := b.Source.URL
	if b.Source.Type != "url" && b.Source.Data != "" {
		mediaType := b.Source.MediaType
		if mediaType == "" {
			mediaType = "image/png"
		}
		u = "data:" + mediaType + ";base64," + b.Source.Data
	}
	if u == "" {
		return nil
	}
	return &oaContentPart{Type: "image_url", ImageURL: &oaImageURL{URL: u}}
}

func flattenText(blocks []ContentBlock) string {
	var first string
	hasFirst := false
	var s strings.Builder
	for _, b := range blocks {
		if b.Type != BlockText {
			continue
		}
		if !hasFirst {
			first = b.Text
			hasFirst = true
			continue
		}
		if s.Len() == 0 {
			s.WriteString(first)
		}
		s.WriteString(b.Text)
	}
	if s.Len() > 0 {
		return s.String()
	}
	return first
}

func (p *openaiProvider) buildBody(req CompletionRequest, stream bool) ([]byte, error) {
	// A non-empty per-request override (req.Thinking) wins over Config.ThinkingType.
	thinkingType := p.cfg.ThinkingType
	if req.Thinking != "" {
		thinkingType = req.Thinking
	}
	// The request is in thinking mode when either a thinking type is set (a
	// `thinking` body field goes out) or a reasoning effort is configured — the
	// same providers that then demand reasoning_content be echoed back.
	thinking := thinkingType != "" || p.cfg.ReasoningEffort != ""

	msgs := toOpenAIMessages(joinSystem(req.System), req.Messages)
	msgs = sanitizeOpenAIMessages(msgs, thinking)

	body := oaReq{
		Model:       p.cfg.Model,
		Messages:    msgs,
		Temperature: req.Temperature,
		Stop:        req.Stop,
		Stream:      stream,
	}
	// The output cap goes into exactly one key. Reasoning models accept only
	// "max_completion_tokens"; everything else still takes "max_tokens", which
	// stays the default so existing configs are untouched.
	if p.cfg.MaxTokensField == MaxTokensFieldCompletion {
		body.MaxCompletionTokens = req.MaxTokens
	} else {
		body.MaxTokens = req.MaxTokens
	}
	// stream_options.include_usage is a streaming-only field; some gateways reject
	// it on a non-streaming request, so send it only when streaming.
	if stream {
		body.StreamOptions = &oaStreamOpts{IncludeUsage: true}
	}
	if thinkingType != "" {
		body.Thinking = &oaThinking{Type: thinkingType}
	}
	body.ReasoningEffort = p.cfg.ReasoningEffort // omitempty drops it when unset
	for _, t := range req.Tools {
		var ot oaTool
		ot.Type = "function"
		ot.Function.Name = t.Name
		ot.Function.Description = t.Description
		ot.Function.Parameters = t.InputSchema
		body.Tools = append(body.Tools, ot)
	}
	if !hasOpenAIImageParts(msgs) {
		return json.Marshal(oaPlainReq{
			Model:               body.Model,
			Messages:            toOpenAIPlainMessages(msgs),
			Tools:               body.Tools,
			MaxTokens:           body.MaxTokens,
			MaxCompletionTokens: body.MaxCompletionTokens,
			Temperature:         body.Temperature,
			Stop:                body.Stop,
			Thinking:            body.Thinking,
			ReasoningEffort:     body.ReasoningEffort,
			Stream:              body.Stream,
			StreamOptions:       body.StreamOptions,
		})
	}
	return json.Marshal(body)
}

// emptyResponseRetries is the DEFAULT bound on how many times a completed-but-
// empty response is re-requested before it is surfaced as-is (override per
// Config with EmptyResponseRetries). Kept low and separate from the
// network-level retries() knob: an empty-response retry re-sends the whole
// prompt (expensive on large contexts), and the failure is effectively binary —
// a transient parser/sampling glitch clears on the next attempt, a deterministic
// stall never does — so a third+ attempt mostly burns tokens.
const emptyResponseRetries = 2

// isEmptyResponseRetryable reports whether a completed response that produced no
// content blocks should be retried. Only a normal stop qualifies: a max_tokens
// truncation is the harness's to escalate (retrying would fight that), and any
// stop that actually carried content never reaches this check.
func isEmptyResponseRetryable(stopReason string) bool {
	return stopReason == "end_turn" || stopReason == ""
}

func (p *openaiProvider) Stream(ctx context.Context, req CompletionRequest) iter.Seq2[StreamEvent, error] {
	return func(yield func(StreamEvent, error) bool) {
		body, err := p.buildBody(req, true)
		if err != nil {
			yield(StreamEvent{}, err)
			return
		}
		for attempt := 0; ; attempt++ {
			resp, err := doStream(ctx, p.cfg, p.cfg.BaseURL+"/chat/completions", body, func(r *http.Request) {
				r.Header.Set("content-type", "application/json")
				r.Header.Set("authorization", "Bearer "+p.cfg.APIKey)
				r.Header.Set("accept", "text/event-stream")
			}, "openai")
			if err != nil {
				yield(StreamEvent{}, err)
				return
			}

			// Consume one attempt's stream. State is fresh per attempt (a retry
			// re-reads from a new response). emitted tracks whether any content
			// event was yielded — a retry only happens when nothing was, so the
			// consumer never sees duplicated content across attempts.
			scan := newSSEScanner(resp.Body)
			started := map[int]bool{}
			var stopReason string
			var usage Usage
			emitted := false
			consumerStopped := false
			var streamErr error
			for {
				_, data, serr := scan.next()
				if serr == io.EOF {
					break
				}
				if serr != nil {
					streamErr = serr
					break
				}
				data = strings.TrimSpace(data)
				if data == "" {
					continue
				}
				if data == "[DONE]" {
					break
				}
				evs, sr, u, ok := parseOpenAIFrameSnapshot(data, started, usage)
				if sr != "" {
					stopReason = sr
				}
				if ok {
					usage = u
				}
				for _, ev := range evs {
					emitted = true
					if !yield(ev, nil) {
						consumerStopped = true
						break
					}
				}
				if consumerStopped {
					break
				}
			}
			resp.Body.Close()

			if consumerStopped {
				return
			}
			if streamErr != nil {
				yield(StreamEvent{}, streamErr)
				return
			}
			// Empty completion: re-request a few times before surfacing it. Safe
			// to retry because nothing was yielded downstream this attempt.
			if !emitted && isEmptyResponseRetryable(stopReason) && attempt < p.cfg.emptyRetries() {
				if !backoffSleep(ctx, p.cfg.emptyRetryDelay(attempt)) {
					yield(StreamEvent{}, ctx.Err())
					return
				}
				continue
			}
			if !yield(StreamEvent{Type: SEMessageDelta, StopReason: stopReason, Usage: usage}, nil) {
				return
			}
			yield(StreamEvent{Type: SEMessageStop}, nil)
			return
		}
	}
}

// Complete performs a real non-streaming completion: it sends stream:false and
// parses the single JSON response body into a full assistant Message. It returns
// the assembled message, the normalized stop reason, and token usage. A 200
// response whose body is an error object (some gateways do this instead of a 4xx)
// is surfaced as an error rather than an empty completion.
func (p *openaiProvider) Complete(ctx context.Context, req CompletionRequest) (Message, string, Usage, error) {
	body, err := p.buildBody(req, false)
	if err != nil {
		return Message{}, "", Usage{}, err
	}
	for attempt := 0; ; attempt++ {
		resp, err := doStream(ctx, p.cfg, p.cfg.BaseURL+"/chat/completions", body, func(r *http.Request) {
			r.Header.Set("content-type", "application/json")
			r.Header.Set("authorization", "Bearer "+p.cfg.APIKey)
			r.Header.Set("accept", "application/json")
		}, "openai")
		if err != nil {
			return Message{}, "", Usage{}, err
		}
		raw, rerr := io.ReadAll(resp.Body)
		resp.Body.Close()
		if rerr != nil {
			return Message{}, "", Usage{}, rerr
		}
		msg, stop, usage, perr := parseOpenAIResponse(raw)
		if perr != nil {
			return Message{}, "", Usage{}, perr
		}
		// Empty completion (no content blocks): re-request a few times before
		// returning it, mirroring the streaming path.
		if len(msg.Content) == 0 && isEmptyResponseRetryable(stop) && attempt < p.cfg.emptyRetries() {
			if !backoffSleep(ctx, p.cfg.emptyRetryDelay(attempt)) {
				return Message{}, "", Usage{}, ctx.Err()
			}
			continue
		}
		return msg, stop, usage, nil
	}
}

// parseOpenAIResponse decodes a non-streaming Chat Completions response body into
// the neutral Message model. reasoning_content/reasoning (a reasoning model's
// thinking) is mapped to a thinking block; content to a text block; tool_calls to
// tool_use blocks — the same shape the streaming path accumulates.
func parseOpenAIResponse(raw []byte) (Message, string, Usage, error) {
	var r struct {
		Choices []struct {
			Message struct {
				Content          string       `json:"content"`
				ReasoningContent string       `json:"reasoning_content"`
				Reasoning        string       `json:"reasoning"`
				ReasoningText    string       `json:"reasoning_text"`
				Refusal          string       `json:"refusal"`
				ToolCalls        []oaToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *openaiUsageUpdate `json:"usage"`
		Error *inBandError       `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return Message{}, "", Usage{}, fmt.Errorf("openai: decode response: %w (body: %s)", err, truncate(string(raw), 500))
	}
	if r.Error != nil {
		return Message{}, "", Usage{}, newInBandError("openai", string(r.Error.Code), r.Error.Type, r.Error.Message, strings.TrimSpace(string(raw)))
	}
	var usage Usage
	if r.Usage != nil {
		usage = r.Usage.merge(usage)
	}
	if len(r.Choices) == 0 {
		return Message{}, "", usage, fmt.Errorf("openai: empty response (no choices; body: %s)", truncate(string(raw), 500))
	}
	ch := r.Choices[0]
	var blocks []ContentBlock
	if think := pickReasoning(ch.Message.ReasoningContent, ch.Message.Reasoning, ch.Message.ReasoningText); think != "" {
		blocks = append(blocks, ContentBlock{Type: BlockThinking, Thinking: think})
	}
	if ch.Message.Content != "" {
		blocks = append(blocks, TextBlock(ch.Message.Content))
	} else if ch.Message.Refusal != "" {
		// A refused turn carries content:null and the reason in `refusal`. Reading
		// only content would hand the caller an empty assistant turn — the model
		// did answer, it just declined.
		blocks = append(blocks, TextBlock(ch.Message.Refusal))
	}
	for _, tc := range ch.Message.ToolCalls {
		in := tc.Function.Arguments
		if strings.TrimSpace(in) == "" {
			in = "{}"
		}
		block := ContentBlock{Type: BlockToolUse, ID: tc.ID, Name: tc.Function.Name, Input: []byte(in)}
		if tc.ExtraContent != nil {
			block.ThoughtSignature = tc.ExtraContent.Google.ThoughtSignature
		}
		blocks = append(blocks, block)
	}
	return Message{Role: RoleAssistant, Content: blocks}, mapOpenAIFinish(ch.FinishReason), usage, nil
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	if max <= 0 {
		return "…"
	}
	end := max
	for end > 0 && !utf8.RuneStart(s[end]) {
		end--
	}
	return s[:end] + "…"
}

// pickReasoning returns the thinking text a Chat Completions payload carries,
// taking the first non-empty field in priority order. Gateways disagree on the
// name: reasoning_content is the DeepSeek style; `reasoning` is what OpenRouter
// and vLLM's reasoning parsers emit; `reasoning_text` shows up on some others.
// Reading only one silently drops a whole turn of thinking — and when the model
// puts everything there (an unclosed </think>), the turn decodes to an empty
// message that looks like the model just said nothing. Trying them in order also
// deduplicates: a gateway that echoes the same text in two fields (e.g. chutes.ai
// sends reasoning_content AND reasoning) contributes it once, not twice.
func pickReasoning(fields ...string) string {
	for _, f := range fields {
		if f != "" {
			return f
		}
	}
	return ""
}

func parseOpenAIFrame(data string, started map[int]bool) (evs []StreamEvent, stopReason string, usage Usage, hasUsage bool) {
	return parseOpenAIFrameSnapshot(data, started, Usage{})
}

func parseOpenAIFrameSnapshot(data string, started map[int]bool, previous Usage) (evs []StreamEvent, stopReason string, usage Usage, hasUsage bool) {
	var f struct {
		Choices []struct {
			Delta struct {
				Content          string       `json:"content"`
				ReasoningContent string       `json:"reasoning_content"`
				Reasoning        string       `json:"reasoning"`
				ReasoningText    string       `json:"reasoning_text"`
				Refusal          string       `json:"refusal"`
				ToolCalls        []oaToolCall `json:"tool_calls"`
			} `json:"delta"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
		Usage *openaiUsageUpdate `json:"usage"`
	}
	if err := json.Unmarshal([]byte(data), &f); err != nil {
		return nil, "", Usage{}, false
	}
	if f.Usage != nil {
		usage = f.Usage.merge(previous)
		hasUsage = true
	}
	if len(f.Choices) == 0 {
		return nil, "", usage, hasUsage
	}
	ch := f.Choices[0]
	if think := pickReasoning(ch.Delta.ReasoningContent, ch.Delta.Reasoning, ch.Delta.ReasoningText); think != "" {
		evs = append(evs, StreamEvent{Type: SEThinkingDelta, Text: think})
	}
	if ch.Delta.Content != "" {
		evs = append(evs, StreamEvent{Type: SETextDelta, Text: ch.Delta.Content})
	}
	if ch.Delta.Refusal != "" {
		// See parseOpenAIResponse: a refusal streams in `refusal`, not `content`.
		evs = append(evs, StreamEvent{Type: SETextDelta, Text: ch.Delta.Refusal})
	}
	for _, tc := range ch.Delta.ToolCalls {
		index := tc.Index
		if !started[tc.Index] && (tc.ID != "" || tc.Function.Name != "") {
			started[tc.Index] = true
			evs = append(evs, StreamEvent{Type: SEToolUseStart, ToolID: tc.ID, ToolName: tc.Function.Name, ToolIndex: &index})
		}
		if tc.Function.Arguments != "" {
			evs = append(evs, StreamEvent{Type: SEToolInputJSON, Text: tc.Function.Arguments, ToolIndex: &index})
		}
		if tc.ExtraContent != nil && tc.ExtraContent.Google.ThoughtSignature != "" {
			evs = append(evs, StreamEvent{Type: SEToolUseSignature, Text: tc.ExtraContent.Google.ThoughtSignature, ToolIndex: &index})
		}
	}
	if ch.FinishReason != "" {
		stopReason = mapOpenAIFinish(ch.FinishReason)
	}
	return evs, stopReason, usage, hasUsage
}

func mapOpenAIFinish(r string) string {
	switch r {
	case "tool_calls":
		return "tool_use"
	case "stop":
		return "end_turn"
	case "length":
		return "max_tokens"
	default:
		return r
	}
}
