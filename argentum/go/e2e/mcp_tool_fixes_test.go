package e2e

import (
	"context"
	"regexp"
	"strings"
	"testing"
	"time"
)

func TestMCP_ToolsDoWhatTheySay(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	url := servePage(t, `<!doctype html><body style="margin:0"><button id="b" style="position:absolute;left:30px;top:40px;width:100px;height:50px">b</button>`)
	spoofed := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--argentum-os=windows"}})
	plain := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, MCPPort: 0})

	first, second := openTab(t, ctx, spoofed, "first", url), openTab(t, ctx, spoofed, "second", url)
	if got := first.call("argentum_stealth_status", nil)["argentum_config_set"]; got != true {
		t.Errorf("spoofed browser: argentum_config_set = %v", got)
	}
	if got := openTab(t, ctx, plain, "", url).call("argentum_stealth_status", nil)["argentum_config_set"]; got != false {
		t.Errorf("plain browser: argentum_config_set = %v", got)
	}

	// A permission is for the agent that sets it, also when it has its own browser context.
	const geolocation = `navigator.permissions.query({name: "geolocation"}).then(p => p.state)`
	second.call("permission_respond", map[string]any{"permission": "geolocation", "setting": "granted"})
	second.waitEval(geolocation, "granted")
	first.waitEval(geolocation, "prompt")
	first.call("permission_respond", map[string]any{"permission": "geolocation", "setting": "denied"})
	first.waitEval(geolocation, "denied")
	second.waitEval(geolocation, "granted")

	snapshot := func(args map[string]any) string {
		text, _ := first.call("page_snapshot", args)["snapshot"].(string)
		return text
	}
	if got := snapshot(map[string]any{"include_boxes": true}); !regexp.MustCompile(`button "b" \(x=30 y=40 w=100 h=50\)`).MatchString(got) {
		t.Errorf("snapshot with boxes:\n%s", got)
	}
	if got := snapshot(nil); strings.Contains(got, "x=30") {
		t.Errorf("snapshot without boxes:\n%s", got)
	}

	// Without tab_id, tools use the newest tab.
	for range 4 {
		var tab struct {
			ID string `json:"tab_id"`
		}
		mustCallToolJSON(t, ctx, first.c, "tab_create", map[string]any{"url": url}, &tab)
		var used struct {
			ID string `json:"tab_id"`
		}
		mustCallToolJSON(t, ctx, first.c, "page_snapshot", nil, &used)
		if used.ID != tab.ID {
			t.Errorf("without tab_id: used %s, want the newest tab %s", used.ID, tab.ID)
		}
	}

	// An agent's proxy is fixed when its browser context is created.
	for _, args := range []map[string]any{
		{"proxy": "http://127.0.0.1:9"},
		{"agent_id": "third", "proxy": "http://127.0.0.1:9", "isolated": false},
	} {
		if res, err := second.c.CallTool(ctx, "session_create", args); err == nil && !res.IsError {
			t.Errorf("session_create(%v) ignored the proxy: %+v", args, res.Content)
		}
	}
}
