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
