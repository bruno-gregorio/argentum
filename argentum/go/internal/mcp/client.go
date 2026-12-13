package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Client is a pure-Go MCP client supporting both Streamable HTTP (+ SSE push) and stdio subprocesses.
type Client struct {
	mode       string // "http" | "stdio"
	mcpURL     string
	httpClient *http.Client
	sessionID  string
	agentID    string
	sessionKey string

	cmd     *exec.Cmd
	stdin   io.WriteCloser
	writeMu sync.Mutex

	nextID    atomic.Int64
	pendingMu sync.Mutex
	pending   map[string]chan RPCResponse

	notifMu sync.Mutex
	notifCh chan RPCNotification
	doneCh  chan struct{}
	closeMu sync.Mutex
	closed  bool
}

// NewHTTPClient creates a Streamable HTTP MCP client targeting mcpURL (e.g. http://127.0.0.1:10787/mcp).
func NewHTTPClient(mcpURL, agentID, sessionKey string) *Client {
	return &Client{
		mode:       "http",
		mcpURL:     mcpURL,
		httpClient: &http.Client{Timeout: 60 * time.Second},
		agentID:    agentID,
		sessionKey: sessionKey,
		pending:    make(map[string]chan RPCResponse),
		notifCh:    make(chan RPCNotification, 128),
		doneCh:     make(chan struct{}),
	}
}

// NewStdioClient spawns cmd (e.g. argentum --mcp-stdio) and attaches an MCP stdio client.
func NewStdioClient(cmd *exec.Cmd) (*Client, error) {
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	c := &Client{
		mode:    "stdio",
		cmd:     cmd,
		stdin:   stdin,
		pending: make(map[string]chan RPCResponse),
		notifCh: make(chan RPCNotification, 128),
		doneCh:  make(chan struct{}),
	}
	go c.readStdioLoop(stdout)
	return c, nil
}

func (c *Client) readStdioLoop(r io.Reader) {
	defer close(c.doneCh)
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var probe struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params any             `json:"params"`
			Result any             `json:"result"`
			Error  *RPCError       `json:"error"`
		}
		if err := json.Unmarshal(line, &probe); err != nil {
			continue
		}
		if len(probe.ID) == 0 || string(probe.ID) == "null" {
			if probe.Method != "" {
				var notif RPCNotification
				if json.Unmarshal(line, &notif) == nil {
					c.pushNotif(notif)
				}
			}
			continue
		}
		var resp RPCResponse
		if err := json.Unmarshal(line, &resp); err == nil {
			key := string(resp.ID)
			c.pendingMu.Lock()
			ch := c.pending[key]
			delete(c.pending, key)
			c.pendingMu.Unlock()
			if ch != nil {
				ch <- resp
			}
		}
	}
	c.failAllPending("stdio closed")
}

func (c *Client) failAllPending(msg string) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for k, ch := range c.pending {
		delete(c.pending, k)
		ch <- RPCResponse{Error: &RPCError{Code: -1, Message: msg}}
	}
}

func (c *Client) pushNotif(n RPCNotification) {
	select {
	case c.notifCh <- n:
	default:
		select {
		case <-c.notifCh:
		default:
		}
		select {
		case c.notifCh <- n:
		default:
		}
	}
}

// Notifications returns a channel of incoming server-to-client MCP notifications.
func (c *Client) Notifications() <-chan RPCNotification {
	return c.notifCh
}

// SessionID returns the active MCP session ID negotiated during Initialize.
func (c *Client) SessionID() string {
	return c.sessionID
}

// Initialize performs the MCP initialize + notifications/initialized handshake (and opens SSE push for HTTP).
func (c *Client) Initialize(ctx context.Context) error {
	params := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities": map[string]any{
			"subscriptions": map[string]any{},
		},
		"clientInfo": map[string]any{
			"name":    "argentum-go-client",
			"version": "1.0",
		},
		"_meta": map[string]any{
			"agent_id":    c.agentID,
			"session_key": c.sessionKey,
		},
	}
	if _, err := c.call(ctx, "initialize", params); err != nil {
		return err
	}
	_ = c.notify(ctx, "notifications/initialized", nil)
	if c.mode == "http" && c.sessionID != "" {
		go c.listenSSE()
	}
	return nil
}

func (c *Client) listenSSE() {
	req, err := http.NewRequest(http.MethodGet, c.mcpURL, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("Mcp-Session-Id", c.sessionID)
	client := &http.Client{}
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer func() { _ = resp.Body.Close() }()

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 16*1024), 4*1024*1024)
	for scanner.Scan() {
		select {
		case <-c.doneCh:
			return
		default:
		}
		line := scanner.Text()
		if strings.HasPrefix(line, "data: ") {
			payload := strings.TrimPrefix(line, "data: ")
			var notif RPCNotification
			if json.Unmarshal([]byte(payload), &notif) == nil && notif.Method != "" {
				c.pushNotif(notif)
			}
		}
	}
}

// ListTools lists all tools exposed on this MCP session.
func (c *Client) ListTools(ctx context.Context) ([]ToolDef, error) {
	raw, err := c.call(ctx, "tools/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Tools []ToolDef `json:"tools"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Tools, nil
}

// CallTool invokes an MCP tool and returns its ToolCallResult.
func (c *Client) CallTool(ctx context.Context, name string, args map[string]any) (ToolCallResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.call(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": args,
	})
	if err != nil {
		return ToolCallResult{}, err
	}
	var res ToolCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return ToolCallResult{}, err
	}
	if res.IsError {
		msg := "tool error"
		if len(res.Content) > 0 && res.Content[0].Text != "" {
			msg = res.Content[0].Text
		}
		return res, errors.New(msg)
	}
	return res, nil
}

// ListResources returns available MCP resources.
func (c *Client) ListResources(ctx context.Context) ([]ResourceDef, error) {
	raw, err := c.call(ctx, "resources/list", map[string]any{})
	if err != nil {
		return nil, err
	}
	var res struct {
		Resources []ResourceDef `json:"resources"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Resources, nil
}

// ReadResource reads an MCP resource URI.
func (c *Client) ReadResource(ctx context.Context, uri string) ([]ResourceContent, error) {
	raw, err := c.call(ctx, "resources/read", map[string]any{"uri": uri})
	if err != nil {
		return nil, err
	}
	var res struct {
		Contents []ResourceContent `json:"contents"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	return res.Contents, nil
}

// SubscribeListen enables unified MCP subscriptions/listen for push events and resource updates.
func (c *Client) SubscribeListen(ctx context.Context, resourceURIs []string) error {
	_, err := c.call(ctx, "subscriptions/listen", map[string]any{
		"events":                true,
		"resourceSubscriptions": resourceURIs,
	})
	return err
}

func (c *Client) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	idBytes, _ := json.Marshal(id)
	rawParams, _ := json.Marshal(params)
	reqObj := RPCRequest{
		JSONRPC: "2.0",
		ID:      idBytes,
		Method:  method,
		Params:  rawParams,
	}

	if c.mode == "stdio" {
		ch := make(chan RPCResponse, 1)
		key := string(idBytes)
		c.pendingMu.Lock()
		c.pending[key] = ch
		c.pendingMu.Unlock()

		b, _ := json.Marshal(reqObj)
		c.writeMu.Lock()
		_, werr := c.stdin.Write(append(b, '\n'))
		c.writeMu.Unlock()
		if werr != nil {
			c.pendingMu.Lock()
			delete(c.pending, key)
			c.pendingMu.Unlock()
			return nil, werr
		}

		select {
		case resp := <-ch:
			if resp.Error != nil {
				return nil, fmt.Errorf("mcp error %d: %s", resp.Error.Code, resp.Error.Message)
			}
			out, _ := json.Marshal(resp.Result)
			return out, nil
		case <-c.doneCh:
			return nil, errors.New("stdio client closed")
		case <-ctx.Done():
			c.pendingMu.Lock()
			delete(c.pending, key)
			c.pendingMu.Unlock()
			return nil, ctx.Err()
		}
	}

	b, _ := json.Marshal(reqObj)
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.mcpURL, bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Accept", "application/json, text/event-stream")
	if c.sessionID != "" {
		httpReq.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	if c.agentID != "" {
		httpReq.Header.Set("X-Argentum-Agent-Id", c.agentID)
	}
	if c.sessionKey != "" {
		httpReq.Header.Set("X-Argentum-Session-Key", c.sessionKey)
	}

	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		c.sessionID = sid
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("http %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	var rpcResp RPCResponse
	if err := json.Unmarshal(body, &rpcResp); err != nil {
		return nil, fmt.Errorf("decode mcp response (%s): %w", string(body), err)
	}
	if rpcResp.Error != nil {
		return nil, fmt.Errorf("mcp error %d: %s", rpcResp.Error.Code, rpcResp.Error.Message)
	}
	out, _ := json.Marshal(rpcResp.Result)
	return out, nil
}

func (c *Client) notify(ctx context.Context, method string, params any) error {
	rawParams, _ := json.Marshal(params)
	reqObj := RPCRequest{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	}
	b, _ := json.Marshal(reqObj)
	if c.mode == "stdio" {
		c.writeMu.Lock()
		_, err := c.stdin.Write(append(b, '\n'))
		c.writeMu.Unlock()
		return err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, c.mcpURL, bytes.NewReader(b))
	if err != nil {
		return err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	if c.sessionID != "" {
		httpReq.Header.Set("Mcp-Session-Id", c.sessionID)
	}
	resp, err := c.httpClient.Do(httpReq)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	return nil
}

// Close closes the MCP session cleanly.
func (c *Client) Close() error {
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	c.closeMu.Unlock()

	if c.mode == "http" {
		close(c.doneCh)
		if c.sessionID != "" {
			req, _ := http.NewRequest(http.MethodDelete, c.mcpURL, nil)
			if req != nil {
				req.Header.Set("Mcp-Session-Id", c.sessionID)
				resp, err := c.httpClient.Do(req)
				if err == nil {
					_ = resp.Body.Close()
				}
			}
		}
		return nil
	}
	if c.stdin != nil {
		_ = c.stdin.Close()
	}
	if c.cmd != nil && c.cmd.Process != nil {
		done := make(chan error, 1)
		go func() { done <- c.cmd.Wait() }()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			_ = c.cmd.Process.Kill()
			<-done
		}
	}
	return nil
}
