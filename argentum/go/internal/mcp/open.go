package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type openRequest struct {
	URLs []string `json:"urls"`
}

// handleOpen opens URLs as ordinary tabs, owned by no agent, for a later `argentum <url>` launch.
func (s *Server) handleOpen(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var req openRequest
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if s.browser == nil {
		http.Error(w, "browser control unavailable", http.StatusServiceUnavailable)
		return
	}
	for _, u := range req.URLs {
		if _, err := s.browser.Send(r.Context(), "", "Target.createTarget", map[string]any{"url": u}); err != nil {
			http.Error(w, fmt.Sprintf("open %s: %v", u, err), http.StatusBadGateway)
			return
		}
	}
	w.WriteHeader(http.StatusNoContent)
}

// OpenInRunning asks the Argentum instance on port to open urls in new tabs.
func OpenInRunning(ctx context.Context, port int, urls []string) error {
	body, err := json.Marshal(openRequest{URLs: urls})
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/open", port), bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusNoContent {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("%s: %s", resp.Status, strings.TrimSpace(string(msg)))
	}
	return nil
}
