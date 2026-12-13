package e2e

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

func TestMCP_CrossBranchStealthAndForegroundRegression(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg := config.DefaultWindowsTestProfile(133742)
	cfgJSON, err := cfg.MarshalJSONString()
	if err != nil {
		t.Fatal(err)
	}

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		Env:        []string{"ARGENTUM_CONFIG=" + cfgJSON},
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-stealth", "task-1")
	for _, route := range []string{"/sites/automation", "/sites/identity", "/sites/foreground-tabs"} {
		var tab struct {
			ID string `json:"tab_id"`
		}
		mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + route}, &tab)

		// Poll window.__DETECTION_RESULT__ via stealth-safe isolated eval_js.
		var report detectserver.SuiteReport
		deadline := time.Now().Add(15 * time.Second)
		for time.Now().Before(deadline) {
			var res struct {
				Value json.RawMessage `json:"value"`
			}
			mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{
				"tab_id":     tab.ID,
				"world":      "page",
				"expression": `window.__DETECTION_RESULT__ && window.__DETECTION_RESULT__.done ? window.__DETECTION_RESULT__ : null`,
			}, &res)
			if len(res.Value) > 0 && string(res.Value) != "null" {
				if err := json.Unmarshal(res.Value, &report); err == nil && report.Done {
					break
				}
			}
			time.Sleep(60 * time.Millisecond)
		}
		if !report.Done {
			t.Fatalf("%s did not complete detection report under MCP", route)
		}
		for _, chk := range report.Checks {
			if !chk.Passed {
				t.Errorf("%s check %q failed under MCP: %s (expected=%q actual=%q)", route, chk.Name, chk.Detail, chk.Expected, chk.Actual)
			}
		}
	}
}

func TestMCP_MiniGameGauntletDeterministicBot(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	dlDir := t.TempDir()
	saveFile := filepath.Join(t.TempDir(), "save.json")
	if err := os.WriteFile(saveFile, []byte(`{"stage":4,"hero":"argentum"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		ExtraArgs:  []string{"--mcp-download-dir=" + dlDir},
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-gamer", "gauntlet")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/game"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#arena"}, nil)

	// Step 1: Dash-jump combo (KeyD + ShiftLeft + Space) in a single timed sequence.
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#arena"}, nil)
	mustCallToolJSON(t, ctx, c, "input_sequence", map[string]any{
		"tab_id": tab.ID,
		"steps": []map[string]any{
			{"at_ms": 0, "type": "key_down", "key": "ShiftLeft"},
			{"at_ms": 15, "type": "key_down", "key": "KeyD"},
			{"at_ms": 60, "type": "key_press", "key": "Space", "hold_ms": 40},
			{"at_ms": 140, "type": "key_up", "key": "KeyD"},
			{"at_ms": 150, "type": "key_up", "key": "ShiftLeft"},
		},
	}, nil)

	// Step 2: Drag gate key across canvas.
	var arenaBox struct {
		X, Y float64
	}
	mustCallToolJSON(t, ctx, c, "element_box", map[string]any{"tab_id": tab.ID, "selector": "#arena"}, &arenaBox)
	mustCallToolJSON(t, ctx, c, "drag_and_drop", map[string]any{
		"tab_id":  tab.ID,
		"mode":    "pointer",
		"start_x": arenaBox.X + 80,
		"start_y": arenaBox.Y + 110,
		"end_x":   arenaBox.X + 480,
		"end_y":   arenaBox.Y + 110,
		"steps":   8,
	}, nil)

	// Step 3: Trigger confirm() gate modal and handle via MCP dialog_handle.
	go func() {
		_, _ = c.CallTool(ctx, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#gate-btn"})
	}()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		contents, err := c.ReadResource(ctx, "argentum://events/pending")
		if err == nil && len(contents) > 0 && strings.Contains(contents[0].Text, "dialog.opened") {
			break
		}
		time.Sleep(40 * time.Millisecond)
	}
	mustCallToolJSON(t, ctx, c, "dialog_handle", map[string]any{"tab_id": tab.ID, "accept": true}, nil)

	// Step 4: Upload save file and verify levelComplete === true.
	mustCallToolJSON(t, ctx, c, "element_upload_files", map[string]any{
		"tab_id":   tab.ID,
		"selector": "#save-import",
		"paths":    []string{saveFile},
	}, nil)

	var gameRes struct {
		Value struct {
			JumpedWhileMoving bool `json:"jumpedWhileMoving"`
			KeyDragged        bool `json:"keyDragged"`
			BossGateConfirmed bool `json:"bossGateConfirmed"`
			SaveImported      bool `json:"saveImported"`
			LevelComplete     bool `json:"levelComplete"`
		} `json:"value"`
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{"tab_id": tab.ID, "world": "page", "expression": `window.__MCP_GAME__.snapshot()`}, &gameRes)
		if gameRes.Value.LevelComplete {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !gameRes.Value.LevelComplete {
		t.Fatalf("mini-game gauntlet did not complete: %+v", gameRes.Value)
	}
}
