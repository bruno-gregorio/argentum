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
// forwarding server-pushed SSE notifications back onto w.
func RunStdioProxy(ctx context.Context, r io.Reader, w io.Writer, mcpURL, agentID, sessionKey string) error {
	httpClient := &http.Client{Timeout: 60 * time.Second}
	var (
		writeMu   sync.Mutex
		sessionID string
		sseOnce   sync.Once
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
		sseOnce.Do(func() {
			go func() {
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, mcpURL, nil)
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
		})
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

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, bytes.NewReader(line))
		if err != nil {
			return err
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
			var rpcReq RPCRequest
			_ = json.Unmarshal(line, &rpcReq)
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
		if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
			sessionID = sid
			startSSE(sid)
		}
		body, rerr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if rerr != nil {
			return rerr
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
