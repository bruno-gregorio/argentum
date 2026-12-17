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

// lockPage locks the pointer when #b is clicked and records every movement reported while it is locked.
// It copies its record to the page that embeds it, if any.
const lockPage = `<!doctype html><body style="margin:0">
<button id="b" style="position:absolute;left:300px;top:200px;width:100px;height:50px">lock</button>
<script>
window.rec = {locked: false, moves: [], trusted: true};
const share = () => parent.postMessage(JSON.stringify(rec), "*");
document.getElementById("b").onclick = () => document.body.requestPointerLock();
document.addEventListener("pointerlockchange", () => { rec.locked = !!document.pointerLockElement; share(); });
addEventListener("mousemove", e => {
  if (!document.pointerLockElement) return;
  rec.moves.push([e.movementX, e.movementY]);
  rec.trusted = rec.trusted && e.isTrusted;
  share();
});
</script>`

// TestMCP_PointerLockReportsExactMovement checks the movement a locked page receives, in the page
// itself, in a background tab, and in an iframe from another site, which has its own widget.
func TestMCP_PointerLockReportsExactMovement(t *testing.T) {
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		if r.URL.Path == "/embed" {
			_, _ = fmt.Fprintf(w, `<!doctype html><body style="margin:0"><script>
window.rec = {locked: false, moves: [], trusted: true};
addEventListener("message", e => { window.rec = JSON.parse(e.data); });
</script><iframe id="app" allow="pointer-lock" style="border:0;width:800px;height:600px" src="%s/"></iframe>`,
				strings.Replace(server.URL, "127.0.0.1", "localhost", 1))
			return
		}
		_, _ = fmt.Fprint(w, lockPage)
	}))
	defer server.Close()
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--window-position=0,0", "--window-size=1200,900"}})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	const total = `rec.moves.reduce((a, m) => [a[0] + m[0], a[1] + m[1]], [0, 0]).join()`
	for _, page := range []struct{ name, path string }{{"page", "/"}, {"background_tab", "/"}, {"cross_site_iframe", "/embed"}} {
		t.Run(page.name, func(t *testing.T) {
			f := openTab(t, ctx, inst, "agent-"+page.name, server.URL+page.path)
			if page.name == "background_tab" {
				openTab(t, ctx, inst, "agent-in-front", server.URL)
			}
			if _, err := f.c.CallTool(ctx, "mouse_move_relative", map[string]any{"tab_id": f.tabID, "dx": 10, "dy": 0}); err == nil {
				t.Error("mouse_move_relative succeeded although the pointer is not locked")
			}
			f.call("mouse_click", map[string]any{"selector": "#b"})
			f.waitEval(`rec.locked`, "true")
			time.Sleep(300 * time.Millisecond)
			if got := f.eval(total); got != "0,0" {
				t.Errorf("locking the pointer moved it by %s: %s", got, f.eval(`JSON.stringify(rec.moves)`))
			}
			for _, move := range []struct {
				args map[string]any
				want string
			}{
				{map[string]any{"dx": 120, "dy": -45}, "120,-45"},
				{map[string]any{"dx": -50, "dy": 10}, "-50,10"},
				{map[string]any{"dx": 100, "dy": -45, "steps": 6, "duration_ms": 60}, "100,-45"}, // Does not divide evenly.
			} {
				f.eval(`rec.moves = []; 0`)
				if page.path == "/embed" {
					f.call("eval_js", map[string]any{"frame": "#app", "world": "page", "expression": `rec.moves = []; 0`})
				}
				f.call("mouse_move_relative", move.args)
				time.Sleep(300 * time.Millisecond)
				if got := f.eval(total); got != move.want {
					t.Errorf("mouse_move_relative(%v) moved the page by %s, want %s: %s", move.args, got, move.want, f.eval(`JSON.stringify(rec.moves)`))
				}
			}
			if got := f.eval(`rec.trusted`); got != "true" {
				t.Error("movement events are not trusted")
			}
		})
	}
}
