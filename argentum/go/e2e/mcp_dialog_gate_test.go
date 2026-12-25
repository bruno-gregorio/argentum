package e2e

import (
	"context"
	"strings"
	"testing"
	"time"
)

// TestMCP_DialogDoesNotHangTools checks that tools that need the page return at once while a dialog
// blocks it, and say so, instead of waiting for the dialog to be answered.
func TestMCP_DialogDoesNotHangTools(t *testing.T) {
	url := servePage(t, `<!doctype html><body style="margin:0">
<button id="b" style="position:absolute;left:100px;top:100px;width:100px;height:50px" onclick="window.answer = prompt('name?')">b</button>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--window-size=1200,900"}})
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Second)
	defer cancel()
	f := openTab(t, ctx, inst, "dialogs", url)

	// quick runs a tool that must answer within a few seconds.
	quick := func(tool string, args map[string]any) (string, error) {
		t.Helper()
		all := map[string]any{"tab_id": f.tabID}
		for k, v := range args {
			all[k] = v
		}
		callCtx, stop := context.WithTimeout(ctx, 6*time.Second)
		defer stop()
		start := time.Now()
		res, err := f.c.CallTool(callCtx, tool, all)
		if took := time.Since(start); took > 4*time.Second {
			t.Errorf("%s took %v", tool, took.Round(time.Millisecond))
		}
		text := ""
		for _, c := range res.Content {
			text += c.Text + "\n"
		}
		return text, err
	}

	t.Run("open_dialog_blocks_page_tools", func(t *testing.T) {
		f.call("mouse_click", map[string]any{"selector": "#b"})
		f.waitPending("dialog.opened", true)
		for _, tc := range []struct {
			tool string
			args map[string]any
		}{
			{"page_snapshot", nil},
			{"dom_query", map[string]any{"selector": "#b"}},
			{"eval_js", map[string]any{"expression": "1"}},
			{"mouse_click", map[string]any{"selector": "#b"}},
			{"element_box", map[string]any{"selector": "#b"}},
			{"wait_for", map[string]any{"selector": "#b"}},
			{"find_in_page", map[string]any{"query": "b"}},
			{"dom_mirror", nil},
		} {
			_, err := quick(tc.tool, tc.args)
			if err == nil || !strings.Contains(err.Error(), "dialog") || !strings.Contains(err.Error(), "dialog_handle") {
				t.Errorf("%s with a dialog open: %v, want an error naming the dialog and dialog_handle", tc.tool, err)
			}
		}
		if _, err := quick("screenshot", nil); err != nil {
			t.Errorf("screenshot with a dialog open: %v", err)
		}
		f.call("dialog_handle", map[string]any{"accept": true, "prompt_text": "x"})
		f.waitEval(`window.answer`, "x")
	})

	t.Run("eval_js_that_opens_a_dialog", func(t *testing.T) {
		text, err := quick("eval_js", map[string]any{"world": "page", "expression": "alert('hi'), 1"})
		if err != nil {
			t.Errorf("eval_js that opens a dialog: %v", err)
		} else if !strings.Contains(text, "pending_events: ") || !strings.Contains(text, "hi") {
			t.Errorf("eval_js does not mention the dialog it opened: %s", text)
		}
		f.waitPending("dialog.opened", true)
		f.call("dialog_handle", map[string]any{"accept": true})
		f.waitPending("dialog.opened", false)
	})

	t.Run("navigate_away_from_beforeunload", func(t *testing.T) {
		f.eval(`addEventListener("beforeunload", e => e.preventDefault()); 0`)
		f.call("mouse_click", map[string]any{"x": 10, "y": 10}) // A page needs user activation to ask.
		text, err := quick("navigate", map[string]any{"url": url + "/next"})
		if err != nil {
			t.Fatalf("navigate away from a beforeunload handler: %v", err)
		}
		if !strings.Contains(text, "pending_events: ") || !strings.Contains(text, "beforeunload") {
			t.Errorf("navigate does not mention the beforeunload dialog: %s", text)
		}
		f.call("dialog_handle", map[string]any{"accept": true})
		f.waitEval(`location.pathname`, "/next")
	})
}
