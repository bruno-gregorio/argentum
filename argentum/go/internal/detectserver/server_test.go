package detectserver

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestRoutesAndHeaders(t *testing.T) {
	srv := httptest.NewServer(NewHandler())
	defer srv.Close()

	htmlRoutes := []string{
		"/",
		"/sites/automation",
		"/sites/identity",
		"/sites/hardware",
		"/sites/graphics",
		"/sites/audio-media",
		"/sites/network-geo",
		"/sites/foreground-tabs",
		"/sites/mcp/input",
		"/sites/mcp/dialogs",
		"/sites/mcp/media",
		"/sites/mcp/isolation",
		"/sites/mcp/game",
	}
	for _, route := range htmlRoutes {
		resp, err := http.Get(srv.URL + route)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", route, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "text/html") {
			t.Fatalf("GET %s Content-Type = %q, want text/html", route, ct)
		}
		if ch := resp.Header.Get("Accept-CH"); ch == "" {
			t.Fatalf("GET %s missing Accept-CH header", route)
		}
	}

	jsRoutes := []string{
		"/sites/identity/worker.js",
		"/sites/identity/shared-worker.js",
		"/sites/identity/sw.js",
		"/sites/graphics/worker.js",
		"/sites/network-geo/worker.js",
	}
	for _, route := range jsRoutes {
		resp, err := http.Get(srv.URL + route)
		if err != nil {
			t.Fatalf("GET %s: %v", route, err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("GET %s status = %d, want 200", route, resp.StatusCode)
		}
		if ct := resp.Header.Get("Content-Type"); !strings.Contains(ct, "application/javascript") {
			t.Fatalf("GET %s Content-Type = %q, want application/javascript", route, ct)
		}
		if route == "/sites/identity/sw.js" && resp.Header.Get("Service-Worker-Allowed") != "/sites/identity/" {
			t.Fatalf("GET %s Service-Worker-Allowed = %q, want /sites/identity/", route, resp.Header.Get("Service-Worker-Allowed"))
		}
	}

	req, _ := http.NewRequest(http.MethodGet, srv.URL+"/api/headers", nil)
	req.Header.Set("User-Agent", "TestAgent/1.0")
	req.Header.Set("Accept-Language", "en-US,en;q=0.9")
	req.Header.Set("Sec-CH-UA-Platform", `"Windows"`)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /api/headers: %v", err)
	}
	defer resp.Body.Close()

	var snap HeaderSnapshot
	if err := json.NewDecoder(resp.Body).Decode(&snap); err != nil {
		t.Fatalf("decode /api/headers: %v", err)
	}
	if snap.UserAgent != "TestAgent/1.0" || snap.AcceptLanguage != "en-US,en;q=0.9" || snap.SecCHUAPlatform != `"Windows"` {
		t.Fatalf("unexpected HeaderSnapshot: %+v", snap)
	}
}
