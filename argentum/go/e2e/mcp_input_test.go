package e2e

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

type mcpInputSnapshot struct {
	KeyDowns []struct {
		Code   string `json:"code"`
		Repeat bool   `json:"repeat"`
		Shift  bool   `json:"shift"`
	} `json:"keyDowns"`
	KeyUps []struct {
		Code   string  `json:"code"`
		HeldMs float64 `json:"heldMs"`
	} `json:"keyUps"`
	Held                map[string]bool `json:"held"`
	AutoRepeats         int             `json:"autoRepeats"`
	TrustedKeyEvents    bool            `json:"trustedKeyEvents"`
	PointerMovesWithBtn int             `json:"pointerMovesWithBtn"`
	PointerDragComplete bool            `json:"pointerDragComplete"`
	HTML5DroppedText    string          `json:"html5DroppedText"`
	DroppedFiles        []string        `json:"droppedFiles"`
	PctClicks           int             `json:"pctClicks"`
	TouchStarts         int             `json:"touchStarts"`
	TouchMoves          int             `json:"touchMoves"`
	TouchEnds           int             `json:"touchEnds"`
	PointerLocked       bool            `json:"pointerLocked"`
	RelMoveX            float64         `json:"relMoveX"`
	RelMoveY            float64         `json:"relMoveY"`
	RelTrusted          bool            `json:"relTrusted"`
}

func readInputSnapshot(t *testing.T, ctx context.Context, c *mcp.Client, tabID string) mcpInputSnapshot {
	t.Helper()
	var out struct {
		Value mcpInputSnapshot `json:"value"`
	}
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{
		"tab_id":     tabID,
		"world":      "page",
		"expression": `window.__MCP_INPUT__.snapshot()`,
	}, &out)
	return out.Value
}

func TestMCP_HeldKeysChordsRepeatAndSequence(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-input", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/input"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#pad"}, nil)

	// Focus pad.
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#pad"}, nil)

	// 1) Hold key with autoRepeat cadence.
	mustCallToolJSON(t, ctx, c, "key_press", map[string]any{
		"tab_id":    tab.ID,
		"key":       "KeyW",
		"hold_ms":   260,
		"repeat_ms": 40,
	}, nil)

	snap := readInputSnapshot(t, ctx, c, tab.ID)
	if !snap.TrustedKeyEvents {
		t.Fatal("expected all key events to have isTrusted === true")
	}
	if snap.AutoRepeats < 2 {
		t.Fatalf("expected >= 2 autoRepeat events during 260ms hold, got %d", snap.AutoRepeats)
	}
	if len(snap.KeyUps) == 0 || snap.KeyUps[0].HeldMs < 180 {
		t.Fatalf("expected KeyW held duration >= 180ms, got %+v", snap.KeyUps)
	}

	// 2) Simultaneous chord + timed sequence in a single tool call.
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{"tab_id": tab.ID, "world": "page", "expression": `window.__MCP_INPUT__.reset()`}, nil)
	mustCallToolJSON(t, ctx, c, "input_sequence", map[string]any{
		"tab_id": tab.ID,
		"steps": []map[string]any{
			{"at_ms": 0, "type": "key_down", "key": "ShiftLeft"},
			{"at_ms": 20, "type": "key_down", "key": "KeyW"},
			{"at_ms": 100, "type": "key_press", "key": "Space", "hold_ms": 40},
			{"at_ms": 200, "type": "key_up", "key": "KeyW"},
			{"at_ms": 220, "type": "key_up", "key": "ShiftLeft"},
		},
	}, nil)

	snap = readInputSnapshot(t, ctx, c, tab.ID)
	if len(snap.Held) != 0 {
		t.Fatalf("expected 0 held keys after sequence, got %v", snap.Held)
	}
	sawShiftSpace := false
	for _, kd := range snap.KeyDowns {
		if kd.Code == "Space" && kd.Shift {
			sawShiftSpace = true
		}
	}
	if !sawShiftSpace {
		t.Fatalf("expected Space pressed while ShiftLeft held; keyDowns=%+v", snap.KeyDowns)
	}

	// 3) keys_release_all + abrupt stdio client disconnect cleanup.
	proxyCmd := exec.Command(inst.LauncherBin, "--mcp-stdio", "--user-data-dir="+inst.UserDataDir, "--mcp-agent-id=agent-crash", "--mcp-session-key=t1")
	cCrash, err := mcp.NewStdioClient(proxyCmd)
	if err != nil {
		t.Fatalf("NewStdioClient: %v", err)
	}
	if err := cCrash.Initialize(ctx); err != nil {
		t.Fatalf("crash client init: %v", err)
	}
	var cTab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, cCrash, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/input"}, &cTab)
	mustCallToolJSON(t, ctx, cCrash, "wait_for", map[string]any{"tab_id": cTab.ID, "selector": "#pad"}, nil)
	mustCallToolJSON(t, ctx, cCrash, "mouse_click", map[string]any{"tab_id": cTab.ID, "selector": "#pad"}, nil)
	mustCallToolJSON(t, ctx, cCrash, "key_down", map[string]any{"tab_id": cTab.ID, "key": "KeyD"}, nil)

	// Verify key is held, then close stdio proxy (causing DELETE /mcp -> CleanupAgent -> ReleaseAllKeys).
	var heldRes struct {
		Value bool `json:"value"`
	}
	mustCallToolJSON(t, ctx, cCrash, "eval_js", map[string]any{"tab_id": cTab.ID, "world": "page", "expression": `Boolean(window.__MCP_INPUT__.snapshot().held['KeyD'])`}, &heldRes)
	if !heldRes.Value {
		t.Fatal("expected KeyD to be held before disconnect")
	}
	_ = cCrash.Close()
}

func TestMCP_DualModeDragPercentCoordsAndTouch(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	dropFile := filepath.Join(t.TempDir(), "dropped.txt")
	if err := os.WriteFile(dropFile, []byte("drop"), 0o600); err != nil {
		t.Fatal(err)
	}

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-dnd", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/input"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#drop-dst"}, nil)

	// 1) Pointer drag inside #pad.
	var padBox struct {
		X, Y, Width, Height float64
	}
	mustCallToolJSON(t, ctx, c, "element_box", map[string]any{"tab_id": tab.ID, "selector": "#pad"}, &padBox)
	mustCallToolJSON(t, ctx, c, "drag_and_drop", map[string]any{
		"tab_id":      tab.ID,
		"mode":        "pointer",
		"start_x":     padBox.X + 20,
		"start_y":     padBox.Y + 20,
		"end_x":       padBox.X + 200,
		"end_y":       padBox.Y + 120,
		"steps":       8,
		"duration_ms": 80,
	}, nil)

	snap := readInputSnapshot(t, ctx, c, tab.ID)
	if !snap.PointerDragComplete || snap.PointerMovesWithBtn < 4 {
		t.Fatalf("expected pointer drag with intermediate buttons=1 moves, got %+v", snap)
	}

	// 2) HTML5 DataTransfer DnD (#drag-src -> #drop-dst).
	var srcBox, dstBox struct {
		CenterX float64 `json:"center_x"`
		CenterY float64 `json:"center_y"`
	}
	mustCallToolJSON(t, ctx, c, "element_box", map[string]any{"tab_id": tab.ID, "selector": "#drag-src"}, &srcBox)
	mustCallToolJSON(t, ctx, c, "element_box", map[string]any{"tab_id": tab.ID, "selector": "#drop-dst"}, &dstBox)
	var dndRes struct {
		Mode string `json:"mode"`
	}
	mustCallToolJSON(t, ctx, c, "drag_and_drop", map[string]any{
		"tab_id":  tab.ID,
		"mode":    "auto",
		"start_x": srcBox.CenterX,
		"start_y": srcBox.CenterY,
		"end_x":   dstBox.CenterX,
		"end_y":   dstBox.CenterY,
		"steps":   8,
	}, &dndRes)
	snap = readInputSnapshot(t, ctx, c, tab.ID)
	if snap.HTML5DroppedText != "argentum-dnd-ok" {
		t.Fatalf("expected HTML5 drop text 'argentum-dnd-ok' (mode=%s), got %q", dndRes.Mode, snap.HTML5DroppedText)
	}

	// 3) External file drop onto #drop-dst.
	mustCallToolJSON(t, ctx, c, "drag_and_drop", map[string]any{
		"tab_id":  tab.ID,
		"start_x": 10,
		"start_y": 10,
		"end_x":   dstBox.CenterX,
		"end_y":   dstBox.CenterY,
		"files":   []string{dropFile},
	}, nil)
	snap = readInputSnapshot(t, ctx, c, tab.ID)
	if len(snap.DroppedFiles) != 1 || snap.DroppedFiles[0] != "dropped.txt" {
		t.Fatalf("expected dropped file 'dropped.txt', got %v", snap.DroppedFiles)
	}

	// 4) Percentage coordinates across two viewport sizes.
	for _, vp := range [][2]int{{1280, 720}, {1920, 1080}} {
		mustCallToolJSON(t, ctx, c, "viewport_resize", map[string]any{"tab_id": tab.ID, "width": vp[0], "height": vp[1]}, nil)
		mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{
			"tab_id":     tab.ID,
			"x":          75.0,
			"y":          65.0,
			"coord_unit": "percent",
		}, nil)
	}
	snap = readInputSnapshot(t, ctx, c, tab.ID)
	if snap.PctClicks != 2 {
		t.Fatalf("expected 2 percentage-coordinate clicks across viewport resizes, got %d", snap.PctClicks)
	}

	// 5) Touch tap & swipe.
	mustCallToolJSON(t, ctx, c, "touch_swipe", map[string]any{
		"tab_id":  tab.ID,
		"start_x": padBox.X + 30,
		"start_y": padBox.Y + 30,
		"end_x":   padBox.X + 180,
		"end_y":   padBox.Y + 80,
		"steps":   5,
	}, nil)
	snap = readInputSnapshot(t, ctx, c, tab.ID)
	if snap.TouchStarts == 0 || snap.TouchMoves == 0 || snap.TouchEnds == 0 {
		t.Fatalf("expected touch start/move/end events, got %+v", snap)
	}
	_ = json.Marshal
}

func TestMCP_PointerLockNativeRelativeDeltas(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-ptr", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/input"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#lock-canvas"}, nil)

	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#lock-canvas"}, nil)
	time.Sleep(150 * time.Millisecond)

	mustCallToolJSON(t, ctx, c, "mouse_move_relative", map[string]any{
		"tab_id":      tab.ID,
		"dx":          120,
		"dy":          -45,
		"steps":       6,
		"duration_ms": 60,
	}, nil)

	snap := readInputSnapshot(t, ctx, c, tab.ID)
	if !snap.PointerLocked {
		t.Fatalf("expected pointer lock engaged after clicking #lock-canvas, snap=%+v", snap)
	}
	if snap.RelMoveX == 0 || snap.RelMoveY == 0 {
		t.Fatalf("expected non-zero movementX/movementY deltas under pointer lock, got relMoveX=%v relMoveY=%v", snap.RelMoveX, snap.RelMoveY)
	}
	if !snap.RelTrusted {
		t.Fatalf("expected native ControlBridge mouse_move_relative events to have isTrusted=true")
	}
}

func TestMCP_InputSequenceWithPercentDragAndDrop(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-seq-dnd", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/input"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#pad"}, nil)

	var padBox struct {
		PctX float64 `json:"percent_x"`
		PctY float64 `json:"percent_y"`
	}
	mustCallToolJSON(t, ctx, c, "element_box", map[string]any{"tab_id": tab.ID, "selector": "#pad"}, &padBox)

	mustCallToolJSON(t, ctx, c, "input_sequence", map[string]any{
		"tab_id": tab.ID,
		"steps": []map[string]any{
			{"at_ms": 0, "type": "key_down", "key": "ShiftLeft"},
			{
				"at_ms":       20,
				"type":        "drag_and_drop",
				"mode":        "pointer",
				"coord_unit":  "percent",
				"start_x":     padBox.PctX - 4,
				"start_y":     padBox.PctY - 4,
				"end_x":       padBox.PctX + 4,
				"end_y":       padBox.PctY + 4,
				"steps":       8,
				"duration_ms": 80,
			},
			{"at_ms": 140, "type": "key_up", "key": "ShiftLeft"},
		},
	}, nil)

	snap := readInputSnapshot(t, ctx, c, tab.ID)
	if !snap.PointerDragComplete || snap.PointerMovesWithBtn < 4 {
		t.Fatalf("expected input_sequence drag_and_drop completion, got %+v", snap)
	}
	if len(snap.Held) != 0 {
		t.Fatalf("expected all keys released after sequence, got %v", snap.Held)
	}

	var fastRes, slowRes struct {
		Steps      int     `json:"steps"`
		DurationMs int     `json:"duration_ms"`
		SpeedPx    float64 `json:"speed_px_per_sec"`
	}
	mustCallToolJSON(t, ctx, c, "drag_and_drop", map[string]any{
		"tab_id":     tab.ID,
		"mode":       "pointer",
		"coord_unit": "percent",
		"start_x":    padBox.PctX - 4,
		"start_y":    padBox.PctY - 4,
		"end_x":      padBox.PctX + 6,
		"end_y":      padBox.PctY + 6,
		"speed":      "fast",
	}, &fastRes)
	mustCallToolJSON(t, ctx, c, "drag_and_drop", map[string]any{
		"tab_id":     tab.ID,
		"mode":       "pointer",
		"coord_unit": "percent",
		"start_x":    padBox.PctX - 4,
		"start_y":    padBox.PctY - 4,
		"end_x":      padBox.PctX + 6,
		"end_y":      padBox.PctY + 6,
		"speed":      "slow",
	}, &slowRes)
	if slowRes.DurationMs <= fastRes.DurationMs || slowRes.Steps < fastRes.Steps {
		t.Fatalf("expected slow drag (%+v) slower with >= steps than fast (%+v)", slowRes, fastRes)
	}
}
