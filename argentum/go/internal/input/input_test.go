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
	spec, err := ResolveKey("KeyW")
	if err != nil || spec.Code != "KeyW" || spec.Key != "w" || spec.WindowsVirtualKeyCode != 87 {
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

func TestDragSpeedParsingTimingAndExecution(t *testing.T) {
	if px, inst, err := ParseDragSpeed("slow"); err != nil || inst || px != 250 {
		t.Fatalf("ParseDragSpeed(slow) = (%v, %v, %v)", px, inst, err)
	}
	if px, inst, err := ParseDragSpeed("instant"); err != nil || !inst || px != 0 {
		t.Fatalf("ParseDragSpeed(instant) = (%v, %v, %v)", px, inst, err)
	}
	if px, inst, err := ParseDragSpeed(400.0); err != nil || inst || px != 400 {
		t.Fatalf("ParseDragSpeed(400) = (%v, %v, %v)", px, inst, err)
	}
	if _, _, err := ParseDragSpeed("ludicrous"); err == nil {
		t.Fatal("expected invalid speed string to fail")
	}

	stepsSlow, durSlow, delaySlow, err := ResolveDragTiming(500, DragOptions{Speed: "slow"})
	if err != nil {
		t.Fatalf("ResolveDragTiming slow: %v", err)
	}
	if durSlow != 2000 || stepsSlow < 32 || delaySlow <= 0 {
		t.Fatalf("unexpected slow timing: steps=%d dur=%dms delay=%v", stepsSlow, durSlow, delaySlow)
	}
	stepsFast, durFast, _, err := ResolveDragTiming(500, DragOptions{Speed: "fast"})
	if err != nil {
		t.Fatalf("ResolveDragTiming fast: %v", err)
	}
	if durFast >= durSlow || stepsFast < 8 {
		t.Fatalf("expected fast (%dms/%d) < slow (%dms/%d)", durFast, stepsFast, durSlow, stepsSlow)
	}
	stepsInst, durInst, delayInst, err := ResolveDragTiming(500, DragOptions{Speed: "instant"})
	if err != nil || durInst != 0 || delayInst != 0 || stepsInst < 2 {
		t.Fatalf("unexpected instant timing: steps=%d dur=%d delay=%v err=%v", stepsInst, durInst, delayInst, err)
	}
	stepsDel, durDel, delayDel, err := ResolveDragTiming(160, DragOptions{StepDelayMs: 25})
	if err != nil || stepsDel != 10 || durDel != 250 || delayDel != 25*time.Millisecond {
		t.Fatalf("unexpected step_delay_ms timing: steps=%d dur=%d delay=%v err=%v", stepsDel, durDel, delayDel, err)
	}

	disp := &mockDispatcher{}
	eng := NewEngine(disp)
	tab := TabRef{TabID: "t-speed", TargetID: "tgt", CDPSessionID: "sess"}
	ctx := context.Background()

	// Compare elapsed wall time between instant and slow pointer drag.
	t0 := time.Now()
	if _, err := eng.DragAndDrop(ctx, tab, DragOptions{
		Mode: "pointer", StartX: 0, StartY: 0, EndX: 25, EndY: 0, Speed: "instant",
	}); err != nil {
		t.Fatalf("instant DragAndDrop: %v", err)
	}
	instElapsed := time.Since(t0)

	t1 := time.Now()
	if err := eng.ExecuteSequence(ctx, tab, []SequenceStep{{
		Type:   "drag_and_drop",
		Mode:   "pointer",
		StartX: 0, StartY: 0, EndX: 50, EndY: 0,
		Speed: "slow",
	}}, 1000, 1000); err != nil {
		t.Fatalf("slow ExecuteSequence drag: %v", err)
	}
	slowElapsed := time.Since(t1)
	if slowElapsed < 150*time.Millisecond || slowElapsed <= instElapsed {
		t.Fatalf("expected slow drag (%v) noticeably slower than instant (%v)", slowElapsed, instElapsed)
	}
}

func TestResolveKeyTypesEveryCharacter(t *testing.T) {
	for r := rune(' '); r <= '~'; r++ {
		spec, err := ResolveKey(string(r))
		if err != nil || spec.Text != string(r) || spec.Key != string(r) || spec.Code == "" || spec.WindowsVirtualKeyCode == 0 {
			t.Errorf("ResolveKey(%q) = %+v, %v", r, spec, err)
		}
	}
	for _, ch := range []string{"é", "ç", "ã", "€", "日", "😀"} {
		if spec, err := ResolveKey(ch); err != nil || spec.Text != ch || spec.Key != ch {
			t.Errorf("ResolveKey(%q) = %+v, %v", ch, spec, err)
		}
	}
	if spec, _ := ResolveKey("!"); spec.Code != "Digit1" || spec.ImpliedModifiers != ModShift {
		t.Errorf("! should be Shift+Digit1, got %+v", spec)
	}
	for _, bad := range []string{"", "Entr", "hello", "KeyÉ"} {
		if spec, err := ResolveKey(bad); err == nil {
			t.Errorf("ResolveKey(%q) = %+v, want an error", bad, spec)
		}
	}
}

func TestKeyPressModifiers(t *testing.T) {
	disp := &mockDispatcher{}
	eng := NewEngine(disp)
	tab := TabRef{TabID: "t1", TargetID: "tgt1", CDPSessionID: "s1"}
	ctx := context.Background()

	press := func(key string, mods ...string) map[string]any {
		t.Helper()
		disp.mu.Lock()
		disp.calls = nil
		disp.mu.Unlock()
		if err := eng.KeyPress(ctx, tab, key, mods, 0, 0); err != nil {
			t.Fatalf("KeyPress(%q): %v", key, err)
		}
		return disp.calls[0].Params
	}
	for _, tc := range []struct{ key, want string }{{"a", "A"}, {"KeyB", "B"}, {"1", "!"}, {"/", "?"}, {"NumpadSubtract", "-"}} {
		if got := press(tc.key, "shift"); got["text"] != tc.want || got["key"] != tc.want {
			t.Errorf("Shift+%s typed %v", tc.key, got)
		}
	}

	press("a", "ctrl")
	if err := eng.MouseMove(ctx, tab, 1, 1, 1, 0); err != nil {
		t.Fatal(err)
	}
	if mods := disp.calls[len(disp.calls)-1].Params["modifiers"]; mods != float64(0) {
		t.Errorf("Ctrl from a finished key press leaked into the mouse: modifiers=%v", mods)
	}
}

func TestTapsHeldKeysAndTyping(t *testing.T) {
	tab := TabRef{TabID: "t", CDPSessionID: "s"}
	ctx := context.Background()
	run := func(steps ...SequenceStep) (time.Duration, int) {
		t.Helper()
		disp := &mockDispatcher{}
		start := time.Now()
		if err := NewEngine(disp).ExecuteSequence(ctx, tab, steps, 800, 600); err != nil {
			t.Fatal(err)
		}
		took, repeats := time.Since(start), 0
		disp.mu.Lock()
		defer disp.mu.Unlock()
		for _, c := range disp.calls {
			if c.Params["autoRepeat"] == true {
				repeats++
			}
		}
		return took, repeats
	}
	ms := func(n int) *int { return &n }

	if took, _ := run(SequenceStep{Type: "key_press", Key: "a"}); took < tapTime {
		t.Errorf("a tap took %v", took)
	}
	var text []SequenceStep
	for range 40 {
		text = append(text, SequenceStep{Type: "key_press", Key: "a"})
	}
	if took, _ := run(text...); took > 10*tapTime {
		t.Errorf("typing 40 characters took %v", took)
	}
	if took, _ := run(SequenceStep{Type: "mouse_click", AtMs: ms(0)}, SequenceStep{Type: "wait", AtMs: ms(5)}); took > tapTime {
		t.Errorf("a tap made the next step late: %v", took)
	}
	hold := []SequenceStep{{Type: "key_down", Key: "d"}, {Type: "wait", DurationMs: 700}, {Type: "key_up", Key: "d"}}
	if _, n := run(hold...); n < 3 || n > 7 {
		t.Errorf("held for 700 ms with %d repeats", n)
	}
	hold[0].RepeatMs = ms(0)
	if _, n := run(hold...); n != 0 {
		t.Errorf("repeat_ms 0 gave %d repeats", n)
	}
	hold[0] = SequenceStep{Type: "key_down", Key: "Shift"}
	hold[2].Key = "Shift"
	if _, n := run(hold...); n != 0 {
		t.Errorf("Shift repeated %d times", n)
	}
}
