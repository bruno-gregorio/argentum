package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// ResolveMCPURL finds a running Argentum MCP endpoint via explicit port/URL or <user-data-dir>/argentum-mcp.json.
func ResolveMCPURL(explicitURL string, port int, userDataDir string) (string, error) {
	if strings.TrimSpace(explicitURL) != "" {
		return strings.TrimSpace(explicitURL), nil
	}
	if userDataDir != "" {
		if info, err := ReadDiscoveryFile(userDataDir); err == nil && info.MCPURL != "" {
			return info.MCPURL, nil
		}
	}
	if port > 0 {
		return fmt.Sprintf("http://127.0.0.1:%d/mcp", port), nil
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", DefaultMCPPort), nil
}

// RunStdioProxy bridges newline-delimited JSON-RPC on r/w to an active Argentum Streamable HTTP MCP server,
// forwarding server-pushed SSE notifications back onto w. When the server stops answering, find returns the
// URL of the one running now, or "".
func RunStdioProxy(ctx context.Context, r io.Reader, w io.Writer, mcpURL, agentID, sessionKey string, find func() string) error {
	httpClient := &http.Client{Timeout: 60 * time.Second}
	var (
		writeMu    sync.Mutex
		sessionID  string
		initialize []byte // The client's first request, for a server that started later.
		stopSSE    = func() {}
	)

	writeLine := func(data []byte) error {
		trimmed := bytes.TrimSpace(data)
		if len(trimmed) == 0 {
			return nil
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err := w.Write(append(trimmed, '\n'))
		return err
	}

	startSSE := func(sid string) {
		stopSSE()
		var sseCtx context.Context
		sseCtx, stopSSE = context.WithCancel(ctx)
		url := mcpURL
		go func() {
			req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, url, nil)
			if err != nil {
				return
			}
			req.Header.Set("Accept", "text/event-stream")
			req.Header.Set("Mcp-Session-Id", sid)
			resp, err := (&http.Client{}).Do(req)
			if err != nil {
				return
			}
			defer func() { _ = resp.Body.Close() }()
			sc := bufio.NewScanner(resp.Body)
			sc.Buffer(make([]byte, 16*1024), 4*1024*1024)
			for sc.Scan() {
				line := sc.Text()
				if strings.HasPrefix(line, "data: ") {
					_ = writeLine([]byte(strings.TrimPrefix(line, "data: ")))
				}
			}
		}()
	}
	defer func() { stopSSE() }()

	post := func(line []byte) ([]byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(line))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json, text/event-stream")
		if sessionID != "" {
			req.Header.Set("Mcp-Session-Id", sessionID)
		}
		if agentID != "" {
			req.Header.Set("X-Argentum-Agent-Id", agentID)
		}
		if sessionKey != "" {
			req.Header.Set("X-Argentum-Session-Key", sessionKey)
		}
		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, err
		}
		defer func() { _ = resp.Body.Close() }()
		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" && sid != sessionID {
			sessionID = sid
			startSSE(sid)
		}
		return io.ReadAll(resp.Body)
	}

	// reconnect moves to the server that runs now, after the browser was restarted.
	reconnect := func() bool {
		if find == nil {
			return false
		}
		url := find()
		if url == "" {
			return false
		}
		mcpURL, sessionID = url, ""
		if initialize != nil {
			if _, err := post(initialize); err != nil {
				return false
			}
		}
		return true
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}

		var rpcReq RPCRequest
		_ = json.Unmarshal(line, &rpcReq)
		if rpcReq.Method == "initialize" {
			initialize = bytes.Clone(line)
		}
		body, err := post(line)
		var netErr *net.OpError
		if errors.As(err, &netErr) && netErr.Op == "dial" && reconnect() { // The request never arrived, so repeating it is safe.
			body, err = post(line)
		}
		if err != nil {
			if len(rpcReq.ID) > 0 && string(rpcReq.ID) != "null" {
				errBytes, _ := json.Marshal(RPCResponse{
					JSONRPC: "2.0",
					ID:      rpcReq.ID,
					Error:   &RPCError{Code: -32000, Message: err.Error()},
				})
				_ = writeLine(errBytes)
			}
			continue
		}
		if len(bytes.TrimSpace(body)) > 0 {
			if err := writeLine(body); err != nil {
				return err
			}
		}
	}

	if sessionID != "" {
		delReq, _ := http.NewRequest(http.MethodDelete, mcpURL, nil)
		if delReq != nil {
			delReq.Header.Set("Mcp-Session-Id", sessionID)
			if resp, err := httpClient.Do(delReq); err == nil {
				_ = resp.Body.Close()
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, os.ErrClosed) {
		return err
	}
	return nil
}
