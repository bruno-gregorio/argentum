package mcp

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/media"
)

// Agents may only act on their own tabs. A refused call must change nothing.
func TestAgentsCannotTouchForeignTabs(t *testing.T) {
	srv := NewServer(ServerConfig{DOMMirrorDir: t.TempDir()})
	t.Cleanup(srv.Close)
	ts := httptest.NewServer(srv.Handler())
	t.Cleanup(ts.Close) // After the clients, whose open streams would block it.
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)
	client := func(agent string) *Client {
		c := NewHTTPClient(ts.URL+"/mcp", agent, "task")
		if err := c.Initialize(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = c.Close() })
		return c
	}
	owner, other := client("owner"), client("other")
	field := func(c *Client, tool, key string, args map[string]any) string {
		t.Helper()
		res, err := c.CallTool(ctx, tool, args)
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		v, _ := res.StructuredContent.(map[string]any)[key].(string)
		return v
	}
	tab := field(owner, "tab_create", "tab_id", nil)
	mirror := field(owner, "dom_mirror", "path", map[string]any{"tab_id": tab})
	stream, err := srv.media.StartVideo(ctx, media.StartVideoOptions{TabID: tab, AgentID: "owner"})
	if err != nil {
		t.Fatal(err)
	}
	dialog := srv.events.Publish(events.Event{Kind: events.KindDialogOpened, AgentID: "owner", SessionKey: "task", TabID: tab, Pending: true})

	for tool, args := range map[string]map[string]any{
		"tab_close":              {"tab_id": tab},
		"tab_lock":               {"tab_id": tab},
		"tab_unlock":             {"tab_id": tab},
		"tab_transfer":           {"tab_id": tab, "to_agent_id": "other"},
		"stream_video_configure": {"stream_id": stream.ID, "fps": 1},
		"stream_video_stop":      {"stream_id": stream.ID},
		"dialog_handle":          {"dialog_id": dialog.ID, "accept": true},
	} {
		if _, err := other.CallTool(ctx, tool, args); err == nil {
			t.Errorf("%s accepted another agent's tab", tool)
		}
	}
	if _, err := other.CallTool(ctx, "stream_video_stop", map[string]any{"tab_id": tab}); err == nil {
		t.Error("stream_video_stop accepted another agent's tab_id")
	}

	if _, err := os.Stat(mirror); err != nil {
		t.Errorf("the owner's DOM mirror is gone: %v", err)
	}
	if _, _, ok := srv.media.StreamOwner(stream.ID); !ok {
		t.Error("the owner's stream was stopped")
	}
	for _, call := range []struct {
		tool string
		args map[string]any
	}{
		{"stream_video_configure", map[string]any{"stream_id": stream.ID, "fps": 5}},
		{"stream_video_stop", map[string]any{"stream_id": stream.ID}},
		{"dialog_handle", map[string]any{"dialog_id": dialog.ID, "accept": true}},
		{"tab_lock", map[string]any{"tab_id": tab}},
		{"tab_close", map[string]any{"tab_id": tab}},
	} {
		if _, err := owner.CallTool(ctx, call.tool, call.args); err != nil {
			t.Errorf("owner's %s: %v", call.tool, err)
		}
	}
}

func TestDialogPolicyIsPerAgent(t *testing.T) {
	srv := NewServer(ServerConfig{})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c := NewHTTPClient(ts.URL+"/mcp", "a", "task")
	if err := c.Initialize(ctx); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()

	if _, err := c.CallTool(ctx, "dialog_configure", map[string]any{"policy": "nonsense"}); err == nil {
		t.Error("dialog_configure accepted an unknown policy")
	}
	if _, err := c.CallTool(ctx, "dialog_configure", map[string]any{"policy": "auto_accept"}); err != nil {
		t.Fatal(err)
	}
	if got := srv.events.DialogPolicy("a"); got != events.PolicyAutoAccept {
		t.Errorf("a's policy = %q", got)
	}
	if got := srv.events.DialogPolicy("b"); got != events.PolicyPauseAndNotify {
		t.Errorf("b's policy changed to %q", got)
	}
}
