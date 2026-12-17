package e2e

import (
	"context"
	"testing"
	"time"
)

// lockPage locks the pointer when #b is clicked and records every movement reported while it is locked.
const lockPage = `<!doctype html><body style="margin:0">
<button id="b" style="position:absolute;left:300px;top:200px;width:100px;height:50px">lock</button>
<script>
window.rec = {locked: false, moves: [], trusted: true};
document.getElementById("b").onclick = () => document.body.requestPointerLock();
document.addEventListener("pointerlockchange", () => { rec.locked = !!document.pointerLockElement; });
addEventListener("mousemove", e => {
  if (!document.pointerLockElement) return;
  rec.moves.push([e.movementX, e.movementY]);
  rec.trusted = rec.trusted && e.isTrusted;
});
</script>`

// TestMCP_PointerLockReportsExactMovement checks the movement a locked page receives.
func TestMCP_PointerLockReportsExactMovement(t *testing.T) {
	url := servePage(t, lockPage)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--window-size=1200,900"}})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	const total = `rec.moves.reduce((a, m) => [a[0] + m[0], a[1] + m[1]], [0, 0]).join()`
	for _, page := range []struct{ name, path string }{{"page", "/"}} {
		t.Run(page.name, func(t *testing.T) {
			f := openTab(t, ctx, inst, "agent-"+page.name, url+page.path)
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
