package e2e

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Neither a page inside Argentum nor one in another browser may reach the MCP server's tools.
func TestMCP_PagesCannotReachServer(t *testing.T) {
	newPage := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.Header().Set("Content-Type", "text/html")
			_, _ = w.Write([]byte(`<!doctype html><body id="page">`))
		}))
	}
	page, other := newPage(), newPage()
	defer page.Close()
	defer other.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--enable-features=RestrictAbusePortsOnLocalhost:localhost_restrict_ports/1", "--disable-features=RestrictAbusePortsOnLocalhost"}})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	f := &promptsFixture{t: t, ctx: ctx, c: newInitializedMCPClient(t, ctx, inst, "agent-pages", "task-1")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, f.c, "tab_create", map[string]any{"url": page.URL}, &tab)
	f.tabID = tab.ID
	mustCallToolJSON(t, ctx, f.c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#page"}, nil)

	f.eval(fmt.Sprintf(`(async () => {
		const reach = url => fetch(url, {method: "POST", mode: "no-cors", body: "{}"}).then(() => "reached", () => "blocked");
		const out = [];
		for (const host of ["127.0.0.1", "localhost", "0.0.0.0"]) out.push(await reach("http://" + host + ":%d/mcp"));
		out.push(await new Promise(done => {
			const ws = new WebSocket("ws://127.0.0.1:%d/streams/video/x");
			ws.onopen = () => done("reached");
			ws.onerror = () => done("blocked");
		}));
		out.push(await reach(%q));
		window.out = out.join();
	})(); 0`, inst.Discovery.Port, inst.Discovery.Port, other.URL))
	f.waitEval(`window.out`, "blocked,blocked,blocked,blocked,reached")

	// Another browser has no port block, but every page's POST carries an Origin.
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, inst.Discovery.MCPURL, strings.NewReader(
		`{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"session_list","arguments":{}}}`))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Origin", page.URL)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("local page in another browser: status %d, want 403", resp.StatusCode)
	}
}
