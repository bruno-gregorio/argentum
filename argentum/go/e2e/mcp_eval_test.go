package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestMCP_EvalJS checks that eval_js awaits promises and reports errors in both worlds.
func TestMCP_EvalJS(t *testing.T) {
	url := servePage(t, `<!doctype html><body><p id="b">page</p><script>window.fromPage = 1</script>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openTab(t, ctx, inst, "agent-eval", url)

	for _, world := range []string{"", "page"} {
		name := world
		if name == "" {
			name = "default"
		}
		eval := func(expr string) (any, error) {
			return f.c.CallTool(ctx, "eval_js", map[string]any{"tab_id": f.tabID, "expression": expr, "world": world})
		}
		t.Run(name, func(t *testing.T) {
			for expr, want := range map[string]string{
				`1 + 1`:               `2`,
				`undefined`:           `null`,
				`Promise.resolve(42)`: `42`,
				`(async () => { await new Promise(r => setTimeout(r, 300)); return "done" })()`: `"done"`,
				`(async () => ({a: 1}))()`: `{"a":1}`,
			} {
				out := f.call("eval_js", map[string]any{"expression": expr, "world": world})
				if got, _ := json.Marshal(out["value"]); string(got) != want {
					t.Errorf("%s = %s, want %s", expr, got, want)
				}
			}
			for _, expr := range []string{`throw new Error("boom")`, `Promise.reject(new Error("boom"))`} {
				if out, err := eval(expr); err == nil || !strings.Contains(err.Error(), "boom") {
					t.Errorf("%s: got %v, error %v, want the page's error", expr, out, err)
				}
			}
			if _, err := eval(`globalThis.kept = 7`); err != nil {
				t.Fatal(err)
			}
			if got := f.call("eval_js", map[string]any{"expression": `globalThis.kept`, "world": world})["value"]; got != float64(7) {
				t.Errorf("a variable from the last call is %v, want 7", got)
			}
		})
	}
	t.Run("default_world_is_isolated", func(t *testing.T) {
		if got := f.call("eval_js", map[string]any{"expression": `typeof fromPage`})["value"]; got != "undefined" {
			t.Errorf("the default world sees the page's variable as %v", got)
		}
	})
}
