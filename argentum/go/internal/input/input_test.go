package input

import (
	"context"
	"encoding/json"
	"math"
	"sync"
	"testing"
	"time"
)

type recordedCall struct {
	Method string
	Params map[string]any
}

type mockDispatcher struct {
	mu       sync.Mutex
	calls    []recordedCall
	relMoves [][2]float64
}

func (m *mockDispatcher) SendCDP(_ context.Context, _, method string, params any) (json.RawMessage, error) {
	b, _ := json.Marshal(params)
	var pm map[string]any
	_ = json.Unmarshal(b, &pm)
	m.mu.Lock()
	m.calls = append(m.calls, recordedCall{Method: method, Params: pm})
	m.mu.Unlock()
	return json.RawMessage(`{}`), nil
}

func (m *mockDispatcher) SubscribeCDPEvents(func(string, string, json.RawMessage)) func() {
	return func() {}
}

func (m *mockDispatcher) RelativeMouseMove(_ context.Context, _ string, dx, dy float64) error {
	m.mu.Lock()
	m.relMoves = append(m.relMoves, [2]float64{dx, dy})
	m.mu.Unlock()
	return nil
}

func TestResolveKeyAndCoordsPercent(t *testing.T) {
	spec := ResolveKey("KeyW")
	if spec.Code != "KeyW" || spec.Key != "w" || spec.WindowsVirtualKeyCode != 87 {
		t.Fatalf("unexpected KeyW spec: %+v", spec)
	}
	x, y, err := ResolveCoords(50, 25, "percent", 1280, 720)
	if err != nil {
		t.Fatalf("ResolveCoords: %v", err)
	}
	if math.Abs(x-640) > 0.01 || math.Abs(y-180) > 0.01 {
		t.Fatalf("got (%.2f, %.2f), want (640, 180)", x, y)
	}
}

func TestKeyPressRepeatAndSequenceReleaseAll(t *testing.T) {
	disp := &mockDispatcher{}
	eng := NewEngine(disp)
	tab := TabRef{TabID: "t1", TargetID: "tgt1", CDPSessionID: "s1"}

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	if err := eng.KeyPress(ctx, tab, "KeyW", nil, 140, 40); err != nil {
		t.Fatalf("KeyPress: %v", err)
	}
	if held := eng.HeldKeys(tab.TabID); len(held) != 0 {
		t.Fatalf("expected 0 held keys after KeyPress, got %v", held)
	}

	disp.mu.Lock()
	autoRepeatSeen := 0
	for _, c := range disp.calls {
		if c.Method == "Input.dispatchKeyEvent" && c.Params["autoRepeat"] == true {
			autoRepeatSeen++
		}
	}
	disp.mu.Unlock()
	if autoRepeatSeen < 1 {
		t.Fatalf("expected autoRepeat keyDown events, got %d", autoRepeatSeen)
	}

	// Sequence leaving KeyW held, then ReleaseAllKeys.
	at0 := 0
	at30 := 30
	err := eng.ExecuteSequence(ctx, tab, []SequenceStep{
		{AtMs: &at0, Type: "key_down", Key: "ShiftLeft"},
		{AtMs: &at30, Type: "key_down", Key: "KeyW"},
	}, 1280, 720)
	if err != nil {
		t.Fatalf("ExecuteSequence: %v", err)
	}
	if held := eng.HeldKeys(tab.TabID); len(held) != 2 {
		t.Fatalf("expected 2 held keys, got %v", held)
	}
	released, err := eng.ReleaseAllKeys(ctx, tab)
	if err != nil || len(released) != 2 {
		t.Fatalf("ReleaseAllKeys: %v, err=%v", released, err)
	}

	// ExecuteSequence supporting drag_and_drop (percent coords) and mouse_wheel.
	disp.mu.Lock()
	disp.calls = nil
	disp.mu.Unlock()
	err = eng.ExecuteSequence(ctx, tab, []SequenceStep{
		{
			AtMs:       &at0,
			Type:       "drag_and_drop",
			Mode:       "pointer",
			StartX:     10,
			StartY:     20,
			EndX:       60,
			EndY:       50,
			CoordUnit:  "percent",
			Steps:      3,
			DurationMs: 15,
		},
		{
			AtMs:      &at30,
			Type:      "mouse_wheel",
			X:         50,
			Y:         50,
			CoordUnit: "percent",
			DeltaY:    -120,
		},
	}, 1000, 500)
	if err != nil {
		t.Fatalf("ExecuteSequence drag+wheel: %v", err)
	}
	disp.mu.Lock()
	var sawMousePressed, sawMouseReleased, sawWheel bool
	for _, call := range disp.calls {
		if call.Method == "Input.dispatchMouseEvent" {
			switch call.Params["type"] {
			case "mousePressed":
				sawMousePressed = true
			case "mouseReleased":
				sawMouseReleased = true
			case "mouseWheel":
				sawWheel = true
			}
		}
	}
	disp.mu.Unlock()
	if !sawMousePressed || !sawMouseReleased || !sawWheel {
		t.Fatalf("expected mousePressed=%v mouseReleased=%v mouseWheel=%v", sawMousePressed, sawMouseReleased, sawWheel)
	}
}
