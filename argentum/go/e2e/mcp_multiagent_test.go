package e2e

import (
	"context"
	"net/http/httptest"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

func TestMCP_ThreeConcurrentAgentsStrictIsolationAndHandoff(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	// 2 Streamable HTTP agents + 1 --mcp-stdio proxy agent.
	cA := newInitializedMCPClient(t, ctx, inst, "agent-alpha", "task-1")
	cB := newInitializedMCPClient(t, ctx, inst, "agent-beta", "task-1")

	proxyCmd := exec.Command(inst.LauncherBin,
		"--mcp-stdio",
		"--user-data-dir="+inst.UserDataDir,
		"--mcp-agent-id=agent-gamma",
		"--mcp-session-key=task-1",
	)
	cC, err := mcp.NewStdioClient(proxyCmd)
	if err != nil {
		t.Fatalf("NewStdioClient: %v", err)
	}
	defer func() { _ = cC.Close() }()
	if err := cC.Initialize(ctx); err != nil {
		t.Fatalf("cC Initialize: %v", err)
	}

	isoURL := srv.URL + "/sites/mcp/isolation"
	var tA, tB, tC struct {
		ID               string `json:"tab_id"`
		BrowserContextID string `json:"browser_context_id"`
		WindowID         int    `json:"window_id"`
	}
	mustCallToolJSON(t, ctx, cA, "tab_create", map[string]any{"url": isoURL}, &tA)
	mustCallToolJSON(t, ctx, cB, "tab_create", map[string]any{"url": isoURL}, &tB)
	mustCallToolJSON(t, ctx, cC, "tab_create", map[string]any{"url": isoURL}, &tC)
	if tA.BrowserContextID != "" {
		t.Fatalf("expected first agent (agent-alpha) to share main window, got browser_context_id=%q", tA.BrowserContextID)
	}
	if tB.BrowserContextID == "" || tC.BrowserContextID == "" || tB.BrowserContextID == tC.BrowserContextID {
		t.Fatalf("expected subsequent distinct agents to receive distinct isolated contexts, got tB=%q tC=%q", tB.BrowserContextID, tC.BrowserContextID)
	}
	if tA.WindowID <= 0 || tB.WindowID != tA.WindowID || tC.WindowID != tA.WindowID {
		t.Fatalf("expected all profiles on the same MCP port to share one browser window, got window_ids tA=%d tB=%d tC=%d", tA.WindowID, tB.WindowID, tC.WindowID)
	}

	for _, pair := range []struct {
		c   *mcp.Client
		tid string
		val string
	}{
		{cA, tA.ID, "alpha-secret"},
		{cB, tB.ID, "beta-secret"},
		{cC, tC.ID, "gamma-secret"},
	} {
		mustCallToolJSON(t, ctx, pair.c, "wait_for", map[string]any{"tab_id": pair.tid, "selector": "#status"}, nil)
		mustCallToolJSON(t, ctx, pair.c, "eval_js", map[string]any{
			"tab_id":     pair.tid,
			"world":      "page",
			"expression": `window.__MCP_ISOLATION__.setMarker("` + pair.val + `")`,
		}, nil)
	}

	// Verify strict cookie/localStorage isolation across agents.
	for _, pair := range []struct {
		c    *mcp.Client
		tid  string
		want string
	}{
		{cA, tA.ID, "alpha-secret"},
		{cB, tB.ID, "beta-secret"},
		{cC, tC.ID, "gamma-secret"},
	} {
		var res struct {
			Value struct {
				Cookie  string `json:"cookie"`
				Local   string `json:"local"`
				Session string `json:"session"`
			} `json:"value"`
		}
		mustCallToolJSON(t, ctx, pair.c, "eval_js", map[string]any{
			"tab_id":     pair.tid,
			"world":      "page",
			"expression": `window.__MCP_ISOLATION__.readMarker()`,
		}, &res)
		if res.Value.Local != pair.want || res.Value.Session != pair.want {
			t.Fatalf("isolation mismatch for %s: got %+v", pair.want, res.Value)
		}
	}

	// Cross-agent access must fail; tabs_list is scoped.
	if _, err := cB.CallTool(ctx, "navigate", map[string]any{"tab_id": tA.ID, "url": isoURL}); err == nil {
		t.Fatal("expected cross-agent navigate to be rejected")
	}
	var listA struct {
		Tabs []struct {
			ID string `json:"tab_id"`
		} `json:"tabs"`
	}
	mustCallToolJSON(t, ctx, cA, "tabs_list", nil, &listA)
	if len(listA.Tabs) != 1 || listA.Tabs[0].ID != tA.ID {
		t.Fatalf("expected agent-alpha to see only its own tab, got %+v", listA.Tabs)
	}

	// Parallel operations across all 3 agents simultaneously.
	var wg sync.WaitGroup
	errs := make(chan error, 3)
	for _, pair := range []struct {
		c   *mcp.Client
		tid string
	}{
		{cA, tA.ID}, {cB, tB.ID}, {cC, tC.ID},
	} {
		wg.Add(1)
		go func(cl *mcp.Client, id string) {
			defer wg.Done()
			if _, err := cl.CallTool(ctx, "key_press", map[string]any{"tab_id": id, "key": "KeyW", "hold_ms": 80}); err != nil {
				errs <- err
			}
		}(pair.c, pair.tid)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("parallel agent input error: %v", err)
	}

	// State export/import + tab transfer.
	var expRes struct {
		AgentID string `json:"agent_id"`
	}
	mustCallToolJSON(t, ctx, cA, "session_export_state", nil, &expRes)
	if expRes.AgentID != "agent-alpha" {
		t.Fatalf("unexpected exported agent_id %q", expRes.AgentID)
	}
	mustCallToolJSON(t, ctx, cA, "tab_transfer", map[string]any{"tab_id": tA.ID, "to_agent_id": "agent-beta", "to_session_key": "handoff"}, nil)
	if _, err := cB.CallTool(ctx, "tab_lock", map[string]any{"tab_id": tA.ID, "ttl_ms": 5000}); err != nil {
		t.Fatalf("tab_lock after transfer: %v", err)
	}
	mustCallToolJSON(t, ctx, cB, "tab_unlock", map[string]any{"tab_id": tA.ID}, nil)
	mustCallToolJSON(t, ctx, cB, "session_close", map[string]any{"agent_id": "agent-beta"}, nil)
}
