package mcp

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHandlerRejectsOtherWebsites(t *testing.T) {
	s := NewServer(ServerConfig{})
	defer s.Close()
	h := s.Handler()

	for _, tc := range []struct {
		name, host, origin string
		want               int
	}{
		{"native client", "127.0.0.1:10787", "", http.StatusOK},
		{"localhost", "localhost:10787", "", http.StatusOK},
		{"ipv6", "[::1]:10787", "", http.StatusOK},
		{"page on this machine", "127.0.0.1:10787", "http://localhost:6274", http.StatusForbidden},
		{"its own page", "127.0.0.1:10787", "http://127.0.0.1:10787", http.StatusForbidden},
		{"website", "127.0.0.1:10787", "https://evil.example", http.StatusForbidden},
		{"look-alike website", "127.0.0.1:10787", "https://localhost.evil.example", http.StatusForbidden},
		{"sandboxed frame", "127.0.0.1:10787", "null", http.StatusForbidden},
		{"DNS rebinding", "evil.example:10787", "", http.StatusForbidden},
	} {
		// A text/plain POST needs no CORS preflight, so any page can send one.
		req := httptest.NewRequest(http.MethodPost, "/mcp", strings.NewReader(
			`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"session_list","arguments":{}}}`))
		req.Header.Set("Content-Type", "text/plain")
		req.Host = tc.host
		if tc.origin != "" {
			req.Header.Set("Origin", tc.origin)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != tc.want {
			t.Errorf("%s: status %d, want %d: %s", tc.name, rec.Code, tc.want, rec.Body)
		}
	}
}
