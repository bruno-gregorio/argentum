package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestMCP_NavigateReturnsStatus(t *testing.T) {
	url := servePage(t, `<!doctype html><button id="b">b</button>`)
	missing := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`<!doctype html><button id="b">missing</button>`))
	}))
	t.Cleanup(missing.Close)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openTab(t, ctx, inst, "status", url)

	if got := f.call("navigate", map[string]any{"url": url})["status"]; got != float64(200) {
		t.Errorf("navigate to a page: status %v, want 200", got)
	}
	if got := f.call("navigate", map[string]any{"url": missing.URL})["status"]; got != float64(404) {
		t.Errorf("navigate to a missing page: status %v, want 404", got)
	}
}
