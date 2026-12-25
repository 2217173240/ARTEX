// Package mcphttp contains remote Streamable HTTP and legacy SSE MCP clients.
//
// The core mcp package only speaks stdio; this adapts an HTTP/JSON-RPC MCP server
// to the same tool.CoreTool shape (mcp__server__tool) WITHOUT touching the SDK.
// It implements the MCP "Streamable HTTP" transport: JSON-RPC over HTTP POST, with
// the server free to answer either as application/json or a text/event-stream (SSE)
// carrying the response. Custom headers (e.g. Authorization) come from the MCP
// row's env map, so a bearer token is configured as {"Authorization":"Bearer …"}.
package mcphttp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Autumn-27/artex/internal/httpsecurity"
	"github.com/Autumn-27/norma/llm"
	"github.com/Autumn-27/norma/permission"
	actool "github.com/Autumn-27/norma/tool"
)

const (
	// ProtocolVersion is the current Streamable HTTP MCP protocol version supported by mcphttp.
	ProtocolVersion = "2025-06-18"
	// LegacySSEProtocolVersion is the legacy HTTP+SSE MCP protocol version supported by mcphttp.
	LegacySSEProtocolVersion = "2024-11-05"

	protocolVersion          = ProtocolVersion
	legacySSEProtocolVersion = LegacySSEProtocolVersion
	// mcpMaxRPCBytes caps a single SSE line or JSON-RPC event payload from an MCP server.
	mcpMaxRPCBytes = 8 * 1024 * 1024
)

// ToolName mirrors mcp.ToolName so remote tools share the mcp__server__tool scheme.
func ToolName(server, name string) string { return "mcp__" + server + "__" + name }

type rpcRequest struct {
	JSONRPC string `json:"jsonrpc"`
	ID      int    `json:"id,omitempty"`
	Method  string `json:"method"`
	Params  any    `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      int             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *rpcError       `json:"error"`
}

type rpcResult struct {
	resp *rpcResponse
	err  error
}

// rpcEnvelope preserves field presence so JSON-RPC 2.0 responses can be
// validated strictly across Streamable JSON, Streamable SSE, and legacy SSE.
type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  json.RawMessage `json:"method"`
	Result  json.RawMessage `json:"result"`
	Error   json.RawMessage `json:"error"`
}

func jsonFieldPresent(raw json.RawMessage) bool {
	return len(raw) > 0 && string(raw) != "null"
}

func decodeRPCResponse(payload []byte, wantID int) (*rpcResponse, bool, error) {
	var env rpcEnvelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return nil, false, errInvalidRPCResponse
	}
	if len(env.Method) > 0 && string(env.Method) != "null" {
		return nil, true, nil
	}
	if env.JSONRPC != "2.0" {
		return nil, false, errInvalidRPCResponse
	}
	if len(env.ID) == 0 || string(env.ID) == "null" {
		return nil, false, errInvalidRPCResponse
	}
	var id int
	if err := json.Unmarshal(env.ID, &id); err != nil || id <= 0 {
		return nil, false, errInvalidRPCResponse
	}
	if wantID > 0 && id != wantID {
		return nil, true, nil
	}
	hasResult, hasError := jsonFieldPresent(env.Result), jsonFieldPresent(env.Error)
	if hasResult == hasError {
		return nil, false, errInvalidRPCResponse
	}
	out := &rpcResponse{JSONRPC: env.JSONRPC, ID: id}
	if hasError {
		var re rpcError
		if err := json.Unmarshal(env.Error, &re); err != nil {
			return nil, false, errInvalidRPCResponse
		}
		out.Error = &re
		return out, false, nil
	}
	out.Result = env.Result
	return out, false, nil
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("mcp rpc error %d: %s", e.Code, e.Message) }

// Client is a connection to one remote MCP server. New uses Streamable HTTP;
// NewSSE uses the legacy GET /sse + POST /message transport.
type Client struct {
	guard     *circuit
	closeOnce sync.Once
	server    string
	url       string
	headers   map[string]string
	http      *http.Client

	mu        sync.Mutex
	nextID    int
	sessionID string
	// renewing makes concurrent calls that find the session expired share one
	// renewal. It is a one-slot lock that a cancelled call can stop waiting for.
	renewing chan struct{}

	// legacySSE is the pre-2025 MCP SSE transport used by servers such as GSL5.
	legacySSE      bool
	messageURL     string
	streamBody     io.ReadCloser
	streamCtx      context.Context
	streamCancel   context.CancelFunc
	streamDone     chan struct{}
	pendingMu      sync.Mutex
	pending        map[int]chan rpcResult
	outputSchemas  map[string]map[string]any // tool -> advertised outputSchema, from the last Tools()
	listTimeout    time.Duration
	protocol       string
	initialized    bool
	sessionExpired atomic.Bool
}

func normalizeHeaders(headers map[string]string) (map[string]string, error) {
	out := make(map[string]string, len(headers))
	for key, value := range headers {
		clean := strings.TrimSpace(key)
		if clean == "" || strings.ContainsAny(clean, "\r\n") {
			return nil, fmt.Errorf("invalid HTTP header name %q", key)
		}
		out[clean] = value
	}
	return out, nil
}

// applyHeaders attaches configured headers to req. Go's http.Transport ignores
// Header["Host"], so Host overrides must be assigned to req.Host directly.
func applyHeaders(req *http.Request, headers map[string]string) {
	for key, value := range headers {
		if strings.EqualFold(key, "Host") {
			req.Host = value
			continue
		}
		req.Header.Set(key, value)
	}
}

// ParseMCPURL parses and validates a configured MCP endpoint URL without ever
// echoing the raw value, which may hold a bare credential pasted by mistake.
func ParseMCPURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return nil, fmt.Errorf("mcp url is not a valid URL (%d characters)", len(raw))
	}
	switch {
	case u.Scheme == "":
		return nil, fmt.Errorf("mcp url is missing a scheme: it must start with http:// or https:// (%d characters given)", len(raw))
	case u.Scheme != "http" && u.Scheme != "https":
		return nil, fmt.Errorf("mcp url scheme %q is not http or https (%d characters given)", u.Scheme, len(raw))
	case u.Host == "":
		return nil, fmt.Errorf("mcp url has no host (%d characters given)", len(raw))
	}
	return u, nil
}

// New connects to a remote MCP endpoint and performs the initialize handshake.
// headers are sent on every request (Authorization, custom API keys, …).
// When insecure is true, TLS certificate verification is skipped so servers that
// present a self-signed certificate can still be reached (issue #108).
func New(ctx context.Context, server, url string, headers map[string]string, insecure bool) (*Client, error) {
	return NewWithOptions(ctx, server, url, headers, insecure, Options{})
}

func NewWithOptions(ctx context.Context, server, url string, headers map[string]string, insecure bool, options Options) (*Client, error) {
	if _, err := ParseMCPURL(url); err != nil {
		return nil, err
	}
	options, err := options.defaults()
	if err != nil {
		return nil, err
	}
	cleanHeaders, err := normalizeHeaders(headers)
	if err != nil {
		return nil, err
	}
	hc := httpsecurity.NewClientWithTransport(
		newSSRFTransport(url, insecure),
		120*time.Second,
		httpsecurity.SameOriginRedirect,
	)
	c := &Client{
		guard:    newCircuit(options),
		server:   server,
		url:      url,
		headers:  cleanHeaders,
		http:     hc,
		protocol: protocolVersion,
		renewing: make(chan struct{}, 1),
	}
	if err := c.initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// NewSSE connects to the legacy MCP SSE transport: a long-lived GET /sse
// announces a per-session POST /message endpoint, while JSON-RPC responses are
// delivered asynchronously as SSE message events.
func NewSSE(ctx context.Context, server, sseURL string, headers map[string]string, insecure bool) (*Client, error) {
	return NewSSEWithOptions(ctx, server, sseURL, headers, insecure, Options{})
}

func NewSSEWithOptions(ctx context.Context, server, sseURL string, headers map[string]string, insecure bool, options Options) (*Client, error) {
	if _, err := ParseMCPURL(sseURL); err != nil {
		return nil, err
	}
	options, err := options.defaults()
	if err != nil {
		return nil, err
	}
	cleanHeaders, err := normalizeHeaders(headers)
	if err != nil {
		return nil, err
	}
	hc := httpsecurity.NewClientWithTransport(
		newSSRFTransport(sseURL, insecure),
		0, // the SSE stream is intentionally long-lived.
		httpsecurity.SameOriginRedirect,
	)
	streamCtx, cancel := context.WithCancel(context.Background())
	setupCtx, setupCancel := context.WithTimeout(ctx, 120*time.Second)
	defer setupCancel()
	stopSetup := context.AfterFunc(setupCtx, cancel)
	defer stopSetup()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, sseURL, nil)
	if err != nil {
		cancel()
		return nil, errors.New("mcp: invalid SSE URL")
	}
	applyHeaders(req, cleanHeaders)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Del("Mcp-Session-Id")
	req.Header.Del("MCP-Protocol-Version")
	resp, err := hc.Do(req)
	if err != nil {
		cancel()
		if setupCtx.Err() != nil {
			return nil, setupCtx.Err()
		}
		return nil, errors.New("mcp: SSE connection failed")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		defer resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("mcp sse http %d", resp.StatusCode)
	}
	reader := bufio.NewReader(resp.Body)
	endpoint, err := readSSEEndpoint(reader, sseURL)
	if err != nil {
		resp.Body.Close()
		cancel()
		if setupCtx.Err() != nil {
			return nil, setupCtx.Err()
		}
		return nil, errors.New("mcp: SSE endpoint negotiation failed")
	}
	stopSetup()
	if err := setupCtx.Err(); err != nil {
		resp.Body.Close()
		cancel()
		return nil, err
	}
	c := &Client{
		guard:        newCircuit(options),
		server:       server,
		url:          sseURL,
		headers:      cleanHeaders,
		http:         hc,
		legacySSE:    true,
		messageURL:   endpoint,
		streamBody:   resp.Body,
		streamCtx:    streamCtx,
		streamCancel: cancel,
		streamDone:   make(chan struct{}),
		pending:      make(map[int]chan rpcResult),
		protocol:     legacySSEProtocolVersion,
	}
	go c.readLegacySSE(reader)
	if err := c.initialize(ctx); err != nil {
		_ = c.Close()
		return nil, err
	}
	return c, nil
}

// readLimitedLine reads one line, delimiter included, and refuses a line
// longer than max. ReadString would buffer the whole line, and a legacy SSE
// peer can withhold the newline.
func readLimitedLine(r *bufio.Reader, max int) (string, error) {
	if max < 0 {
		max = 0
	}
	var b strings.Builder
	for {
		frag, err := r.ReadSlice('\n')
		if len(frag) > max || b.Len() > max-len(frag) {
			return "", fmt.Errorf("mcp sse line exceeds %d bytes", max)
		}
		b.Write(frag)
		if err == nil || !errors.Is(err, bufio.ErrBufferFull) || len(frag) == 0 {
			return b.String(), err
		}
	}
}

func readSSEEndpoint(r *bufio.Reader, base string) (string, error) {
	b, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	baseScheme := strings.ToLower(b.Scheme)
	if b.Opaque != "" || b.User != nil || (baseScheme != "http" && baseScheme != "https") || b.Hostname() == "" {
		return "", errors.New("mcp: invalid SSE base URL")
	}
	for {
		line, err := readLimitedLine(r, mcpMaxRPCBytes)
		if err != nil {
			return "", fmt.Errorf("mcp sse endpoint: %w", err)
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		candidate := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if candidate == "" {
			continue
		}
		u, err := url.Parse(candidate)
		if err != nil || u.User != nil {
			return "", errors.New("mcp: invalid SSE endpoint URL")
		}
		resolved := b.ResolveReference(u)
		if resolved.User != nil || !httpsecurity.SameOrigin(b, resolved) {
			return "", fmt.Errorf("mcp sse endpoint has a different origin")
		}
		return resolved.String(), nil
	}
}

func (c *Client) readLegacySSE(r *bufio.Reader) {
	defer close(c.streamDone)
	for {
		line, err := readLimitedLine(r, mcpMaxRPCBytes)
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		payload := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if payload == "" {
			continue
		}
		response, skip, decErr := decodeRPCResponse([]byte(payload), 0)
		if skip {
			continue
		}
		if decErr != nil {
			// If the malformed envelope carried an integer ID matching a waiting call,
			// fail that call immediately rather than waiting for the 120s timeout.
			var rawID struct {
				ID int `json:"id"`
			}
			if json.Unmarshal([]byte(payload), &rawID) == nil && rawID.ID > 0 {
				c.pendingMu.Lock()
				ch := c.pending[rawID.ID]
				delete(c.pending, rawID.ID)
				c.pendingMu.Unlock()
				if ch != nil {
					ch <- rpcResult{err: decErr}
				}
			}
			continue
		}
		c.pendingMu.Lock()
		ch := c.pending[response.ID]
		delete(c.pending, response.ID)
		c.pendingMu.Unlock()
		if ch != nil {
			ch <- rpcResult{resp: response}
		}
	}
}

func (c *Client) initialize(ctx context.Context) error {
	version := c.protocol
	if version == "" {
		version = protocolVersion
	}
	result, err := c.call(ctx, "initialize", map[string]any{
		"protocolVersion": version,
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "artex", "version": "0.2"},
	})
	if err != nil {
		return err
	}
	selected, err := negotiatedProtocol(result, c.legacySSE)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.protocol = selected
	c.initialized = true
	c.mu.Unlock()
	return c.notify(ctx, "notifications/initialized", map[string]any{})
}

func negotiatedProtocol(result json.RawMessage, legacySSE bool) (string, error) {
	var response struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	if err := json.Unmarshal(result, &response); err != nil {
		return "", fmt.Errorf("mcp: invalid initialize result: %w", err)
	}
	version := response.ProtocolVersion
	if legacySSE && version == legacySSEProtocolVersion || !legacySSE && (version == protocolVersion || version == "2025-03-26") {
		return version, nil
	}
	return "", fmt.Errorf("mcp: unsupported negotiated protocol version %q", version)
}

// applyProtocolHeader keeps transport state authoritative over custom headers.
func (c *Client) applyProtocolHeader(req *http.Request) {
	c.mu.Lock()
	version, initialized := c.protocol, c.initialized
	c.mu.Unlock()
	req.Header.Del("MCP-Protocol-Version")
	if initialized {
		req.Header.Set("MCP-Protocol-Version", version)
	}
}

// Discovery bounds for tools/list paging (variables only so tests can use small values).
var (
	maxToolPages    = 100
	maxToolEntries  = 5000
	maxCursorBytes  = 4096
	defaultListWait = 120 * time.Second
)

// Tools lists every page of the server's tools and adapts them to CoreTools. The catalog is
// all-or-nothing: it is returned only after every page validated (opaque nextCursor followed
// to completion, pages, entries and total time bounded, repeated cursors and duplicate tool
// names rejected). On any failure the error is returned and no partial catalog, so callers keep
// their previous complete snapshot and can surface the refresh error.
func (c *Client) Tools(ctx context.Context) ([]actool.CoreTool, error) {
	ctx, cancel := context.WithTimeout(ctx, c.listBudget())
	defer cancel()
	var all []remoteTool
	names := map[string]bool{}
	seenCursors := map[string]bool{}
	cursor := ""
	for page := 1; ; page++ {
		if page > maxToolPages {
			return nil, fmt.Errorf("mcp: tools/list has more than %d pages", maxToolPages)
		}
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, fmt.Errorf("mcp: tools/list page %d: %w", page, err)
		}
		var res struct {
			Tools      []remoteTool    `json:"tools"`
			NextCursor json.RawMessage `json:"nextCursor"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("mcp: tools/list page %d: invalid result: %w", page, err)
		}
		for _, rt := range res.Tools {
			if rt.Name == "" {
				return nil, fmt.Errorf("mcp: tools/list page %d: tool without a name", page)
			}
			if names[rt.Name] {
				return nil, fmt.Errorf("mcp: tools/list page %d: duplicate tool name %q", page, rt.Name)
			}
			if len(all) >= maxToolEntries {
				return nil, fmt.Errorf("mcp: tools/list has more than %d tools", maxToolEntries)
			}
			names[rt.Name] = true
			all = append(all, rt)
		}
		next := ""
		if jsonFieldPresent(res.NextCursor) {
			if err := json.Unmarshal(res.NextCursor, &next); err != nil {
				return nil, fmt.Errorf("mcp: tools/list page %d: nextCursor is not a string", page)
			}
		}
		if next == "" {
			break // last page
		}
		if len(next) > maxCursorBytes {
			return nil, fmt.Errorf("mcp: tools/list page %d: nextCursor exceeds %d bytes", page, maxCursorBytes)
		}
		if seenCursors[next] || next == cursor {
			return nil, fmt.Errorf("mcp: tools/list page %d: server repeated a cursor", page)
		}
		seenCursors[next] = true
		cursor = next
	}
	out := make([]actool.CoreTool, 0, len(all))
	schemas := map[string]map[string]any{}
	for _, rt := range all {
		out = append(out, c.wrap(rt))
		if rt.OutputSchema != nil {
			schemas[rt.Name] = rt.OutputSchema
		}
	}
	c.mu.Lock()
	c.outputSchemas = schemas
	c.mu.Unlock()
	return out, nil
}

// listBudget is the total time allowed for one full tools/list discovery.
func (c *Client) listBudget() time.Duration {
	if c.listTimeout > 0 {
		return c.listTimeout
	}
	return defaultListWait
}

type remoteTool struct {
	Name        string         `json:"name"`
	Description string         `json:"description"`
	InputSchema map[string]any `json:"inputSchema"`
	// OutputSchema, when advertised, is what a result's structuredContent is validated against.
	OutputSchema map[string]any `json:"outputSchema"`
}

func (c *Client) wrap(rt remoteTool) actool.CoreTool {
	schema := rt.InputSchema
	if schema == nil {
		schema = map[string]any{"type": "object"}
	}
	full := ToolName(c.server, rt.Name)
	return actool.Build(actool.Spec{
		Name:        full,
		Description: rt.Description,
		Schema:      schema,
		Permissions: func(context.Context, json.RawMessage, permission.Context) permission.Decision {
			return permission.AskUser("call MCP tool " + full + "?")
		},
		Run: func(ctx context.Context, in json.RawMessage, tc *actool.ToolContext) (actool.Result, error) {
			// Malformed input is refused before anything is sent to the remote tool.
			args, err := outboundArguments(in)
			if err != nil {
				return actool.Errorf("Error: " + err.Error()), nil
			}
			raw, err := c.call(ctx, "tools/call", map[string]any{"name": rt.Name, "arguments": args})
			if err != nil {
				return actool.Errorf("Error: " + err.Error()), nil
			}
			res, err := decodeResult(raw, rt.OutputSchema)
			if err != nil {
				return actool.Errorf("Error: " + err.Error()), nil
			}
			text := res.agentText()
			if text == "" {
				return actool.Result{IsError: res.IsError}, nil
			}
			// 与内置/自定义工具一致：超长输出走 Capture——按会话 MaxOutputChars（默认
			// 30000）截断，配了 ToolOutputDir 时全量溢写到磁盘只留 head + 指针，避免大
			// MCP 结果整段灌爆上下文。
			return actool.Result{Content: []llm.ContentBlock{llm.TextBlock(actool.Capture(tc, text))}, IsError: res.IsError}, nil
		},
	})
}

// Call invokes one tool and returns its text (ScopeSentry answers with a single JSON text
// block): the concatenated text blocks, or, when there are none, the compact structuredContent
// JSON. A result with only unsupported content is an error, not an empty success; isError
// becomes an error carrying the text. Unlike the CoreTool wrapper from Tools(), this bypasses
// the agent permission (AskUser) layer - it is meant for backend batch jobs (e.g. asset sync)
// that call MCP tools programmatically. Use CallResult for the full decoded result.
func (c *Client) Call(ctx context.Context, tool string, args any) (string, error) {
	res, err := c.CallResult(ctx, tool, args)
	if err != nil {
		return "", err
	}
	text, terr := res.callText()
	if res.IsError {
		if text == "" {
			text = strings.Join(res.Segments, "\n")
		}
		return text, fmt.Errorf("mcp tool %q error: %s", tool, text)
	}
	if terr != nil {
		return "", terr
	}
	return text, nil
}

// CallResult invokes one tool and returns the decoded result (see Result). args must marshal to
// a JSON object (nil means none); structuredContent is validated against the outputSchema the
// last successful Tools() advertised for the tool, if any. An isError result is returned with
// IsError set, not as an error.
func (c *Client) CallResult(ctx context.Context, tool string, args any) (*Result, error) {
	data, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("mcp: encode arguments: %w", err)
	}
	arguments, err := outboundArguments(data)
	if err != nil {
		return nil, fmt.Errorf("mcp: %w", err)
	}
	raw, err := c.call(ctx, "tools/call", map[string]any{"name": tool, "arguments": arguments})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	schema := c.outputSchemas[tool]
	c.mu.Unlock()
	return decodeResult(raw, schema)
}

// Alive reports whether the remote MCP transport and session remain usable.
func (c *Client) Alive() bool {
	if c == nil {
		return false
	}
	if c.guard != nil && c.guard.ctx.Err() != nil {
		return false
	}
	if c.sessionExpired.Load() {
		return false
	}
	if c.legacySSE && c.streamDone != nil {
		select {
		case <-c.streamDone:
			return false
		default:
		}
	}
	return true
}

// Close terminates the MCP session best-effort (DELETE with the session id, per the
// Streamable HTTP spec). Servers that don't track sessions simply ignore it.
func (c *Client) Close() error {
	c.closeOnce.Do(func() { c.circuit().close(); c.closeTransport(); c.http.CloseIdleConnections() })
	return nil
}

func (c *Client) closeTransport() error {
	if c.legacySSE {
		if c.streamCancel != nil {
			c.streamCancel()
		}
		if c.streamBody != nil {
			_ = c.streamBody.Close()
		}
		select {
		case <-c.streamDone:
		case <-time.After(time.Second):
		}
		return nil
	}
	c.mu.Lock()
	sid := c.sessionID
	c.mu.Unlock()
	if sid == "" {
		return nil
	}
	cleanupCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cleanupCtx, http.MethodDelete, c.url, nil)
	if err != nil {
		return nil
	}
	applyHeaders(req, c.headers)
	req.Header.Set("Mcp-Session-Id", sid)
	c.applyProtocolHeader(req)
	if resp, err := c.http.Do(req); err == nil {
		resp.Body.Close()
	}
	return nil
}

// --- JSON-RPC over Streamable HTTP ---

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.mu.Unlock()
	resp, err := c.roundTrip(ctx, rpcRequest{JSONRPC: "2.0", ID: id, Method: method, Params: params}, true)
	if err != nil {
		return nil, err
	}
	if resp == nil {
		return nil, fmt.Errorf("mcp: empty response for %s", method)
	}
	if resp.Error != nil {
		return nil, resp.Error
	}
	return resp.Result, nil
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	_, err := c.roundTrip(ctx, rpcRequest{JSONRPC: "2.0", Method: method, Params: params}, false)
	return err
}

var errInvalidRPCResponse = errors.New("mcp: invalid RPC response")

type httpStatusError struct {
	code int
}

func (e httpStatusError) Error() string {
	return fmt.Sprintf("mcp: upstream HTTP %d", e.code)
}

// roundTrip POSTs one JSON-RPC frame. When expectResp is false (a notification) the
// server replies 202 Accepted with no body. Otherwise the reply is parsed from JSON
// or from an SSE stream, whichever the server chose.
// A Streamable HTTP server that restarted or dropped the session answers 404; per
// the Streamable HTTP spec, the client opens one new session and retries the
// unprocessed frame once.
func (c *Client) roundTrip(ctx context.Context, body rpcRequest, expectResp bool) (*rpcResponse, error) {
	data, err := json.Marshal(body)
	if err != nil {
		return nil, errors.New("mcp: invalid request parameters")
	}
	g := c.circuit()
	a, err := g.acquire(ctx)
	if err != nil {
		return nil, err
	}
	callCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	stop := context.AfterFunc(g.ctx, cancel)
	defer func() { stop(); cancel() }()
	response, expired, err := c.transportRoundTrip(callCtx, body.ID, data, expectResp)
	var renewalErr error
	if expired != "" && body.Method != "initialize" && body.Method != "notifications/initialized" {
		renewCtx := callCtx
		if c.http != nil && c.http.Timeout > 0 {
			var renewCancel context.CancelFunc
			renewCtx, renewCancel = context.WithTimeout(callCtx, c.http.Timeout)
			defer renewCancel()
		}
		if rerr := c.renewSession(renewCtx, expired); rerr != nil {
			c.sessionExpired.Store(true)
			renewalErr = rerr
			err = rerr
		} else {
			response, expired, err = c.transportRoundTrip(callCtx, body.ID, data, expectResp)
			if expired != "" {
				c.sessionExpired.Store(true)
			}
		}
	} else if expired != "" {
		c.sessionExpired.Store(true)
	}
	if err == nil && expectResp && (response == nil || response.JSONRPC != "2.0" || response.ID != body.ID || (response.Error == nil && len(response.Result) == 0)) {
		err = errInvalidRPCResponse
	}
	canceled := ctx.Err() != nil || g.ctx.Err() != nil
	g.finish(a, err, canceled)
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if g.ctx.Err() != nil {
		return nil, ErrClosed
	}
	if renewalErr != nil {
		return nil, fmt.Errorf("mcp: session expired, renewal failed: %w", renewalErr)
	}
	if err != nil {
		var statusErr httpStatusError
		switch {
		case errors.Is(err, context.DeadlineExceeded):
			return nil, errors.New("mcp: transport request timed out")
		case errors.Is(err, errInvalidRPCResponse):
			return nil, errors.New("mcp: invalid RPC response")
		case errors.As(err, &statusErr):
			return nil, fmt.Errorf("mcp: upstream HTTP %d", statusErr.code)
		default:
			return nil, errors.New("mcp: transport request failed")
		}
	}
	return response, nil
}

func (c *Client) renewSlot() chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.renewing == nil {
		c.renewing = make(chan struct{}, 1)
	}
	return c.renewing
}

// renewSession replaces the expired session, unless another call already did.
// The handshake runs on a separate Client, so calls in flight never see a
// half-open session and a failed renewal is tried again by the next call.
func (c *Client) renewSession(ctx context.Context, expired string) error {
	slot := c.renewSlot()
	select {
	case slot <- struct{}{}:
		defer func() { <-slot }()
	case <-ctx.Done():
		return ctx.Err()
	}
	c.mu.Lock()
	renewed := c.sessionID != expired
	c.mu.Unlock()
	if renewed {
		return nil
	}
	fresh := &Client{
		server:   c.server,
		url:      c.url,
		headers:  c.headers,
		http:     c.http,
		protocol: protocolVersion,
	}
	defer fresh.circuit().close()
	if err := fresh.initialize(ctx); err != nil {
		if fresh.sessionID != "" {
			cleanupTimeout := 5 * time.Second
			if c.http != nil && c.http.Timeout > 0 && c.http.Timeout < cleanupTimeout {
				cleanupTimeout = c.http.Timeout
			}
			if ctx.Err() != nil {
				go func() {
					cctx, cancel := context.WithTimeout(context.Background(), cleanupTimeout)
					defer cancel()
					fresh.closeSession(cctx)
				}()
			} else {
				cctx, cancel := context.WithTimeout(ctx, cleanupTimeout)
				defer cancel()
				fresh.closeSession(cctx)
			}
		}
		return err
	}
	c.mu.Lock()
	c.sessionID, c.protocol, c.initialized = fresh.sessionID, fresh.protocol, true
	c.mu.Unlock()
	c.sessionExpired.Store(false)
	return nil
}

func (c *Client) closeSession(ctx context.Context) {
	c.mu.Lock()
	sid := c.sessionID
	c.mu.Unlock()
	if sid == "" {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, c.url, nil)
	if err != nil {
		return
	}
	applyHeaders(req, c.headers)
	req.Header.Set("Mcp-Session-Id", sid)
	c.applyProtocolHeader(req)
	if resp, err := c.http.Do(req); err == nil {
		resp.Body.Close()
	}
}

func (c *Client) transportRoundTrip(ctx context.Context, reqID int, data []byte, expectResp bool) (_ *rpcResponse, expired string, _ error) {
	if c.legacySSE {
		out, err := c.legacyRoundTrip(ctx, reqID, data, expectResp)
		return out, "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	applyHeaders(req, c.headers)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	c.applyProtocolHeader(req)
	c.mu.Lock()
	sid := c.sessionID
	c.mu.Unlock()
	req.Header.Del("Mcp-Session-Id")
	if sid != "" {
		req.Header.Set("Mcp-Session-Id", sid)
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()

	// Capture the session id the server assigns on initialize.
	if sid == "" {
		if got := resp.Header.Get("Mcp-Session-Id"); got != "" {
			c.mu.Lock()
			c.sessionID = got
			c.mu.Unlock()
		}
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		if sid != "" && resp.StatusCode == http.StatusNotFound {
			expired = sid
		}
		return nil, expired, httpStatusError{code: resp.StatusCode}
	}
	if !expectResp {
		return nil, "", nil // notification — no JSON-RPC body to parse
	}
	if mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type")); err == nil && mediaType == "text/event-stream" {
		out, err := parseSSE(resp.Body, reqID)
		return out, "", err
	}
	rawBody, err := io.ReadAll(io.LimitReader(resp.Body, int64(mcpMaxRPCBytes)+1))
	if err != nil {
		return nil, "", fmt.Errorf("mcp: read json response: %w", err)
	}
	if len(rawBody) > mcpMaxRPCBytes {
		return nil, "", errInvalidRPCResponse
	}
	out, skip, err := decodeRPCResponse(rawBody, reqID)
	if err != nil || skip {
		return nil, "", errInvalidRPCResponse
	}
	return out, "", nil
}

// legacyRoundTrip posts to the endpoint announced by GET /sse. The HTTP POST
// only acknowledges receipt; the JSON-RPC response arrives on the SSE stream.
func (c *Client) legacyRoundTrip(ctx context.Context, reqID int, data []byte, expectResp bool) (*rpcResponse, error) {
	select {
	case <-c.streamDone:
		return nil, errors.New("mcp sse stream closed")
	default:
	}

	var responseCh chan rpcResult
	if expectResp {
		responseCh = make(chan rpcResult, 1)
		c.pendingMu.Lock()
		c.pending[reqID] = responseCh
		c.pendingMu.Unlock()
		defer func() {
			c.pendingMu.Lock()
			delete(c.pending, reqID)
			c.pendingMu.Unlock()
		}()
	}
	postCtx, postCancel := context.WithCancel(ctx)
	defer postCancel()
	if c.streamCtx != nil {
		stopPost := context.AfterFunc(c.streamCtx, postCancel)
		defer stopPost()
	}
	req, err := http.NewRequestWithContext(postCtx, http.MethodPost, c.messageURL, bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	applyHeaders(req, c.headers)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	req.Header.Del("Mcp-Session-Id")
	c.applyProtocolHeader(req)
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, httpStatusError{code: resp.StatusCode}
	}
	if !expectResp {
		return nil, nil
	}
	select {
	case res := <-responseCh:
		return res.resp, res.err
	case <-c.streamDone:
		select {
		case res := <-responseCh:
			return res.resp, res.err
		default:
		}
		return nil, errors.New("mcp sse stream closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// parseSSE reads an SSE stream and returns the first data frame that is a JSON-RPC
// response matching wantID (server-to-client requests/notifications are skipped).
func parseSSE(r io.Reader, wantID int) (*rpcResponse, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), mcpMaxRPCBytes)
	var dataBuf strings.Builder
	flush := func() (*rpcResponse, bool, error) {
		if dataBuf.Len() == 0 {
			return nil, false, nil
		}
		payload := dataBuf.String()
		dataBuf.Reset()
		out, skip, err := decodeRPCResponse([]byte(payload), wantID)
		if err != nil {
			return nil, false, err
		}
		if skip {
			return nil, false, nil
		}
		return out, true, nil
	}
	for sc.Scan() {
		line := sc.Text()
		if line == "" { // event boundary
			if resp, ok, err := flush(); err != nil {
				return nil, err
			} else if ok {
				return resp, nil
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			dataBuf.WriteString(strings.TrimSpace(line[len("data:"):]))
		}
	}
	if resp, ok, err := flush(); err != nil {
		return nil, err
	} else if ok {
		return resp, nil
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return nil, fmt.Errorf("mcp: no matching response in event stream")
}
