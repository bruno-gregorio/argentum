package e2e

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestMCP_InputThatOpensDialogReturns checks that input whose handler opens a dialog does not wait for
// the dialog to be answered. Chromium holds the reply to such input until then.
func TestMCP_InputThatOpensDialogReturns(t *testing.T) {
	url := servePage(t, `<!doctype html><body style="margin:0">
<button id="b" style="position:absolute;left:100px;top:100px;width:100px;height:50px">b</button>
<script>
window.answers = [];
const ask = e => { if (window.on === e.type) answers.push(confirm("from " + e.type)); };
for (const type of ["click", "mousedown", "mouseup", "keydown"]) document.getElementById("b").addEventListener(type, ask);
</script>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--window-size=1200,900"}})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()

	for _, tc := range []struct {
		name, on, tool string
		args           map[string]any
	}{
		{"mouse_click", "click", "mouse_click", map[string]any{"selector": "#b"}},
		{"mouse_click_on_mousedown", "mousedown", "mouse_click", map[string]any{"selector": "#b"}},
		{"mouse_up", "mouseup", "mouse_up", nil},
		{"key_press", "keydown", "key_press", map[string]any{"key": "a"}},
		{"touch_tap", "click", "touch_tap", map[string]any{"x": 150, "y": 125}},
		{"input_sequence", "click", "input_sequence", map[string]any{"steps": []any{
			map[string]any{"type": "mouse_click", "x": 150, "y": 125},
		}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := openTab(t, ctx, inst, "agent-"+tc.name, url)
			if tc.tool == "mouse_up" {
				f.call("mouse_down", map[string]any{"x": 150, "y": 125})
			}
			f.eval(`document.getElementById("b").focus(); window.on = "` + tc.on + `"; 0`)

			args := map[string]any{"tab_id": f.tabID}
			for k, v := range tc.args {
				args[k] = v
			}
			callCtx, stop := context.WithTimeout(ctx, 8*time.Second)
			defer stop()
			start := time.Now()
			res, err := f.c.CallTool(callCtx, tc.tool, args)
			if err != nil {
				t.Errorf("%s did not return while its dialog was open (%v): %v", tc.tool, time.Since(start).Round(time.Millisecond), err)
			} else if last := res.Content[len(res.Content)-1].Text; !strings.HasPrefix(last, "pending_events: ") || !strings.Contains(last, "from "+tc.on) {
				t.Errorf("%s does not mention the dialog it opened: %s", tc.tool, last)
			}

			f.waitPending("dialog.opened", true)
			f.call("dialog_handle", map[string]any{"accept": true})
			f.waitEval(`answers.join()`, "true")

			// The tab takes input again, with no button or key left down.
			f.eval(`window.on = ""; window.after = []; for (const k of ["mousedown", "mouseup"]) addEventListener(k, e => after.push(k + e.buttons)); 0`)
			f.call("mouse_click", map[string]any{"selector": "#b"})
			f.waitEval(`after.join()`, "mousedown1,mouseup0")
		})
	}
}
