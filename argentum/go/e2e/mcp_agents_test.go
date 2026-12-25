package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// openTab gives an agent its own client and a tab at url, ready once #b exists.
func openTab(t *testing.T, ctx context.Context, inst *mcpBrowserInstance, agent, url string) *promptsFixture {
	t.Helper()
	f := &promptsFixture{t: t, ctx: ctx, c: newInitializedMCPClient(t, ctx, inst, agent, "task-1")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, f.c, "tab_create", map[string]any{"url": url}, &tab)
	f.tabID = tab.ID
	f.call("wait_for", map[string]any{"selector": "#b"})
	return f
}

// call runs a tool on the fixture's tab and returns its JSON result.
func (f *promptsFixture) call(tool string, args map[string]any) map[string]any {
	f.t.Helper()
	all := map[string]any{"tab_id": f.tabID}
	for k, v := range args {
		all[k] = v
	}
	out := map[string]any{}
	mustCallToolJSON(f.t, f.ctx, f.c, tool, all, &out)
	return out
}

// refused checks that a tool call fails. It adds no tab_id, so that args name exactly what is refused.
func (f *promptsFixture) refused(tool string, args map[string]any) {
	f.t.Helper()
	if res, err := f.c.CallTool(f.ctx, tool, args); err == nil {
		f.t.Errorf("%s(%v) was not refused: %+v", tool, args, res.Content)
	}
}

func servePage(t *testing.T, html string) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(html))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestMCP_AgentsCannotDisturbEachOther(t *testing.T) {
	url := servePage(t, `<!doctype html><button id="b">b</button>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// The first agent uses the main profile, later ones their own BrowserContext.
	a := openTab(t, ctx, inst, "agent-first", url)
	b := openTab(t, ctx, inst, "agent-second", url)

	t.Run("lock", func(t *testing.T) {
		a.t, b.t = t, t
		b.refused("tab_lock", map[string]any{"tab_id": a.tabID, "ttl_ms": 60000})
		a.call("mouse_click", map[string]any{"selector": "#b"})
		a.call("tab_lock", nil)
		b.refused("tab_unlock", map[string]any{"tab_id": a.tabID})
		a.call("tab_unlock", nil)
	})

	t.Run("close and streams", func(t *testing.T) {
		a.t, b.t = t, t
		mirror, _ := a.call("dom_mirror", nil)["path"].(string)
		stream := a.call("stream_video_start", map[string]any{"codec": "mjpeg"})["stream_id"]
		b.refused("tab_close", map[string]any{"tab_id": a.tabID})
		b.refused("stream_video_configure", map[string]any{"stream_id": stream, "fps": 1})
		b.refused("stream_video_stop", map[string]any{"stream_id": stream})
		b.refused("stream_video_stop", map[string]any{"tab_id": a.tabID})
		if _, err := os.Stat(mirror); err != nil {
			t.Errorf("the DOM mirror is gone: %v", err)
		}
		if n := a.call("media_status", nil)["video_capturers"]; n != 1.0 {
			t.Errorf("video_capturers = %v, want 1", n)
		}
		if ok := a.call("stream_video_stop", map[string]any{"stream_id": stream})["stopped"]; ok != true {
			t.Errorf("the owner could not stop its stream")
		}

		audio := a.call("stream_audio_start", map[string]any{"format": "ogg"})["stream_id"]
		b.refused("stream_audio_stop", map[string]any{"stream_id": audio})
		if ok := a.call("stream_audio_stop", map[string]any{"stream_id": audio})["stopped"]; ok != true {
			t.Errorf("the owner could not stop its audio stream")
		}
	})

	t.Run("dialog", func(t *testing.T) {
		a.t, b.t = t, t
		// Another agent's policy leaves this agent's dialogs alone.
		b.call("dialog_configure", map[string]any{"policy": "auto_dismiss"})
		a.eval(`setTimeout(() => { window.answer = confirm("sure?") }); 0`)
		a.waitPending("dialog.opened", true)
		contents, err := a.c.ReadResource(ctx, "argentum://events/pending")
		if err != nil {
			t.Fatal(err)
		}
		var pending []struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal([]byte(contents[0].Text), &pending); err != nil || len(pending) != 1 {
			t.Fatalf("pending = %s (%v)", contents[0].Text, err)
		}
		b.refused("dialog_handle", map[string]any{"dialog_id": pending[0].ID, "accept": false})
		a.call("dialog_handle", map[string]any{"dialog_id": pending[0].ID, "accept": true})
		a.waitEval(`window.answer`, "true")

		b.eval(`setTimeout(() => { window.answer = confirm("sure?") }); 0`)
		b.waitEval(`window.answer`, "false")
		b.refused("dialog_configure", map[string]any{"policy": "sometimes"})
	})

	t.Run("cookies", func(t *testing.T) {
		a.t, b.t = t, t
		for _, f := range []*promptsFixture{a, b} {
			f.eval(`document.cookie = "who=` + f.tabID + `;max-age=999"; 0`)
		}
		if got := fmt.Sprint(a.call("cookies_get", nil)); !strings.Contains(got, a.tabID) || strings.Contains(got, b.tabID) {
			t.Errorf("cookies_get = %s", got)
		}
		a.call("cookies_clear", nil)
		a.waitEval(`document.cookie`, "")
		b.waitEval(`document.cookie`, "who="+b.tabID)
		b.call("cookies_clear", nil)
		b.waitEval(`document.cookie`, "")
	})

	t.Run("exported state", func(t *testing.T) {
		a.t, b.t = t, t
		a.eval(`document.cookie = "login=a;max-age=999"; localStorage.login = "a"; 0`)
		state, err := a.c.CallTool(ctx, "session_export_state", nil)
		if err != nil {
			t.Fatal(err)
		}
		b.call("session_import_state", map[string]any{"state_json": state.Content[0].Text})
		b.waitEval(`document.cookie + "|" + localStorage.login`, "login=a|a")
	})

	t.Run("owner closes", func(t *testing.T) {
		a.t = t
		a.call("tab_activate", nil)
		a.call("tab_close", nil)
		if got := fmt.Sprint(a.call("tabs_list", nil)); strings.Contains(got, a.tabID) {
			t.Errorf("closed tab still listed: %s", got)
		}
	})
}

func TestMCP_SessionProxy(t *testing.T) {
	var hits atomic.Int32
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host == "proxied.test" {
			hits.Add(1)
		}
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<p id="b">through the proxy</p>`))
	}))
	defer proxy.Close()
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c := newInitializedMCPClient(t, ctx, inst, "agent-proxy", "task-1")
	mustCallToolJSON(t, ctx, c, "session_create", map[string]any{"proxy": proxy.URL}, nil)
	openTab(t, ctx, inst, "agent-proxy", "http://proxied.test/")
	if hits.Load() == 0 {
		t.Error("the session's proxy was not used")
	}
}

func TestMCP_IsolatedFlagAndTabQuota(t *testing.T) {
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		WaitForMCP: true,
		Headless:   true,
		ExtraArgs:  []string{"--mcp-isolated", "--mcp-max-tabs-per-agent=1"},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()
	c := newInitializedMCPClient(t, ctx, inst, "agent-a", "task-1")
	var tab struct {
		BrowserContextID string `json:"browser_context_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", nil, &tab)
	if tab.BrowserContextID == "" {
		t.Error("--mcp-isolated left the first agent in the main profile")
	}
	if _, err := c.CallTool(ctx, "tab_create", nil); err == nil || !strings.Contains(err.Error(), "quota") {
		t.Errorf("second tab: %v, want a quota error", err)
	}
	// The quota is per agent.
	mustCallToolJSON(t, ctx, newInitializedMCPClient(t, ctx, inst, "agent-b", "task-1"), "tab_create", nil, nil)
}
