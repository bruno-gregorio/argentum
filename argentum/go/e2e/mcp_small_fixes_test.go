package e2e

import (
	"context"
	"strings"
	"testing"
	"time"
)

// smallFixesTab opens a page with a button and a select in a new browser.
func smallFixesTab(t *testing.T) (*mcpBrowserInstance, *promptsFixture) {
	t.Helper()
	url := servePage(t, `<!doctype html><button id="b">b</button>
<select id="s"><option>one</option><option selected>two</option></select>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	return inst, openTab(t, ctx, inst, "small", url)
}

func TestMCP_InvalidSelectorFails(t *testing.T) {
	_, f := smallFixesTab(t)
	for _, tc := range []struct {
		tool string
		args map[string]any
	}{
		{"dom_query", map[string]any{"tab_id": f.tabID, "selector": "###"}},
		{"wait_for", map[string]any{"tab_id": f.tabID, "selector": "###", "timeout_ms": 3000}},
	} {
		start := time.Now()
		_, err := f.c.CallTool(f.ctx, tc.tool, tc.args)
		if err == nil || !strings.Contains(err.Error(), "selector") {
			t.Errorf("%s with an invalid selector: %v, want a selector error", tc.tool, err)
		}
		if took := time.Since(start); took > 2*time.Second {
			t.Errorf("%s with an invalid selector took %v", tc.tool, took.Round(time.Millisecond))
		}
	}
}

func TestMCP_EmptyListsAreLists(t *testing.T) {
	inst, f := smallFixesTab(t)
	for _, tc := range []struct{ tool, field string }{{"network_requests", "requests"}, {"console_messages", "messages"}} {
		res, err := f.c.CallTool(f.ctx, tc.tool, map[string]any{"tab_id": f.tabID})
		if err != nil || !strings.Contains(res.Content[0].Text, `"`+tc.field+`": [`) {
			t.Errorf("%s with nothing recorded: %v %+v, want an empty list", tc.tool, err, res.Content)
		}
	}
	empty := newInitializedMCPClient(t, f.ctx, inst, "small", "empty")
	if _, err := empty.CallTool(f.ctx, "session_create", map[string]any{}); err != nil {
		t.Fatal(err)
	}
	if res, err := empty.CallTool(f.ctx, "session_list", nil); err != nil || strings.Contains(res.Content[0].Text, "null") {
		t.Errorf("session_list with an empty session: %v %+v", err, res.Content)
	}
}

func TestMCP_SnapshotMarksSelectedOption(t *testing.T) {
	_, f := smallFixesTab(t)
	snap, _ := f.call("page_snapshot", nil)["snapshot"].(string)
	if !strings.Contains(snap, `"two" selected`) || strings.Contains(snap, `"one" selected`) {
		t.Errorf("snapshot does not mark the selected option:\n%s", snap)
	}
}
