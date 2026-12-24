package input

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
	"sync"
	"time"
)

// Dispatcher abstracts CDP + ControlBridge input calls for clean testability.
type Dispatcher interface {
	SendCDP(ctx context.Context, cdpSessionID, method string, params any) (json.RawMessage, error)
	SubscribeCDPEvents(fn func(method, sessionID string, params json.RawMessage)) (unsubscribe func())
	RelativeMouseMove(ctx context.Context, targetID string, dx, dy float64) error
}

// TabRef identifies a tab target for input operations.
type TabRef struct {
	TabID        string
	TargetID     string
	CDPSessionID string
}

// MouseButton constants matching CDP.
const (
	ButtonNone   = "none"
	ButtonLeft   = "left"
	ButtonMiddle = "middle"
	ButtonRight  = "right"
)

func buttonBit(button string) int {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "", "left":
		return 1
	case "right":
		return 2
	case "middle":
		return 4
	default:
		return 0
	}
}

func normalizeButton(button string) string {
	switch strings.ToLower(strings.TrimSpace(button)) {
	case "", "left":
		return ButtonLeft
	case "right":
		return ButtonRight
	case "middle":
		return ButtonMiddle
	default:
		return ButtonNone
	}
}

const (
	// tapTime is how long a tap lasts by default. A page that reads which keys and buttons are down
	// once per frame would miss a shorter one.
	tapTime = 25 * time.Millisecond

	// KeyboardRepeat makes a held key repeat like one on a keyboard: after a pause, then steadily.
	KeyboardRepeat = -1

	keyboardRepeatDelay    = 500 * time.Millisecond
	keyboardRepeatInterval = 33 * time.Millisecond
)

// ResolveCoords converts coordinates expressed in "px" (default) or "percent" (0..100) into CSS viewport pixels.
func ResolveCoords(x, y float64, unit string, viewportW, viewportH float64) (float64, float64, error) {
	switch strings.ToLower(strings.TrimSpace(unit)) {
	case "", "px", "pixel", "pixels":
		return x, y, nil
	case "percent", "%", "pct":
		if viewportW <= 0 || viewportH <= 0 {
			return 0, 0, errors.New("viewport dimensions unavailable for percentage coordinate resolution")
		}
		return (x / 100.0) * viewportW, (y / 100.0) * viewportH, nil
	default:
		return 0, 0, fmt.Errorf("unsupported coord_unit %q (expected px or percent)", unit)
	}
}

type tabInputState struct {
	mu           sync.Mutex
	heldKeys     map[string]KeySpec // KeySpec.id() -> KeySpec
	extraMods    int
	buttonsMask  int
	mouseX       float64
	mouseY       float64
	repeatCancel map[string]context.CancelFunc
}

func newTabInputState() *tabInputState {
	return &tabInputState{
		heldKeys:     make(map[string]KeySpec),
		repeatCancel: make(map[string]context.CancelFunc),
	}
}

func (s *tabInputState) currentModifiers() int {
	m := s.extraMods
	for _, spec := range s.heldKeys {
		m |= spec.ModifierBit
	}
	return m
}

// Engine manages stateful keyboard, pointer, drag-and-drop, Pointer Lock, touch, and timed sequence inputs per tab.
type Engine struct {
	disp Dispatcher

	mu     sync.Mutex
	states map[string]*tabInputState // tabID -> state
}

// NewEngine creates an input engine backed by disp.
func NewEngine(disp Dispatcher) *Engine {
	return &Engine{
		disp:   disp,
		states: make(map[string]*tabInputState),
	}
}

func (e *Engine) stateFor(tabID string) *tabInputState {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.states[tabID]
	if !ok {
		st = newTabInputState()
		e.states[tabID] = st
	}
	return st
}

// HeldKeys returns the sorted list of DOM codes currently held on tabID.
func (e *Engine) HeldKeys(tabID string) []string {
	st := e.stateFor(tabID)
	st.mu.Lock()
	defer st.mu.Unlock()
	out := make([]string, 0, len(st.heldKeys))
	for code := range st.heldKeys {
		out = append(out, code)
	}
	sort.Strings(out)
	return out
}

// KeyDown presses and holds key. It repeats every repeatMs, or like on a keyboard with KeyboardRepeat,
// or not at all with 0.
func (e *Engine) KeyDown(ctx context.Context, tab TabRef, key string, modifiers []string, repeatMs int) error {
	spec, err := ResolveKey(key)
	if err != nil {
		return err
	}
	st := e.stateFor(tab.TabID)

	st.mu.Lock()
	if cancel, ok := st.repeatCancel[spec.id()]; ok {
		cancel()
		delete(st.repeatCancel, spec.id())
	}
	st.extraMods = ModifiersMask(modifiers)
	_, alreadyHeld := st.heldKeys[spec.id()]
	st.heldKeys[spec.id()] = spec
	mods := st.currentModifiers()
	st.mu.Unlock()

	if err := e.dispatchKeyEvent(ctx, tab.CDPSessionID, "keyDown", spec, mods, alreadyHeld); err != nil {
		return err
	}

	first, interval := time.Duration(repeatMs)*time.Millisecond, time.Duration(repeatMs)*time.Millisecond
	if repeatMs == KeyboardRepeat && spec.ModifierBit == 0 {
		first, interval = keyboardRepeatDelay, keyboardRepeatInterval
	}
	if interval > 0 {
		repCtx, cancel := context.WithCancel(context.Background())
		st.mu.Lock()
		st.repeatCancel[spec.id()] = cancel
		st.mu.Unlock()

		go func() {
			ticker := time.NewTicker(first)
			defer ticker.Stop()
			for {
				select {
				case <-repCtx.Done():
					return
				case <-ticker.C:
					ticker.Reset(interval)
					st.mu.Lock()
					_, stillHeld := st.heldKeys[spec.id()]
					curMods := st.currentModifiers()
					st.mu.Unlock()
					if !stillHeld {
						return
					}
					sendCtx, sCancel := context.WithTimeout(repCtx, time.Second)
					_ = e.dispatchKeyEvent(sendCtx, tab.CDPSessionID, "keyDown", spec, curMods, true)
					sCancel()
				}
			}
		}()
	}
	return nil
}

// KeyUp releases a held key.
func (e *Engine) KeyUp(ctx context.Context, tab TabRef, key string) error {
	spec, err := ResolveKey(key)
	if err != nil {
		return err
	}
	st := e.stateFor(tab.TabID)

	st.mu.Lock()
	if cancel, ok := st.repeatCancel[spec.id()]; ok {
		cancel()
		delete(st.repeatCancel, spec.id())
	}
	delete(st.heldKeys, spec.id())
	mods := st.currentModifiers()
	if len(st.heldKeys) == 0 {
		// Modifiers passed with a key end with it, or later clicks would inherit them.
		st.extraMods = 0
	}
	st.mu.Unlock()

	return e.dispatchKeyEvent(ctx, tab.CDPSessionID, "keyUp", spec, mods, false)
}

// KeyPress presses key, holds it for holdMs (emitting autoRepeat every repeatMs, or 50 ms), and releases it.
// Without holdMs, it is a tap.
func (e *Engine) KeyPress(ctx context.Context, tab TabRef, key string, modifiers []string, holdMs, repeatMs int) error {
	return e.keyPress(ctx, tab, key, modifiers, holdMs, repeatMs, tapTime)
}

func (e *Engine) keyPress(ctx context.Context, tab TabRef, key string, modifiers []string, holdMs, repeatMs int, tap time.Duration) error {
	hold := time.Duration(holdMs) * time.Millisecond
	if holdMs <= 0 {
		hold, repeatMs = tap, 0
	} else if repeatMs <= 0 {
		repeatMs = 50
	}
	if err := e.KeyDown(ctx, tab, key, modifiers, repeatMs); err != nil {
		return err
	}
	if err := sleepCtx(ctx, hold); err != nil {
		_ = e.KeyUp(context.Background(), tab, key)
		return err
	}
	return e.KeyUp(ctx, tab, key)
}

// ReleaseAllKeys releases every currently held key and held mouse button on tabID.
func (e *Engine) ReleaseAllKeys(ctx context.Context, tab TabRef) ([]string, error) {
	st := e.stateFor(tab.TabID)

	st.mu.Lock()
	for code, cancel := range st.repeatCancel {
		cancel()
		delete(st.repeatCancel, code)
	}
	specs := make([]KeySpec, 0, len(st.heldKeys))
	released := make([]string, 0, len(st.heldKeys))
	for code, spec := range st.heldKeys {
		specs = append(specs, spec)
		released = append(released, code)
		delete(st.heldKeys, code)
	}
	st.extraMods = 0
	btnMask := st.buttonsMask
	mx, my := st.mouseX, st.mouseY
	st.buttonsMask = 0
	st.mu.Unlock()

	var firstErr error
	for _, spec := range specs {
		if err := e.dispatchKeyEvent(ctx, tab.CDPSessionID, "keyUp", spec, 0, false); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	for _, btn := range []string{ButtonLeft, ButtonRight, ButtonMiddle} {
		if btnMask&buttonBit(btn) != 0 {
			_ = e.dispatchMouseEvent(ctx, tab.CDPSessionID, "mouseReleased", mx, my, btn, 0, 1, 0)
		}
	}
	sort.Strings(released)
	return released, firstErr
}

func (e *Engine) dispatchKeyEvent(ctx context.Context, cdpSessionID, eventType string, spec KeySpec, modifiers int, autoRepeat bool) error {
	spec = spec.withModifiers(modifiers)
	modifiers |= spec.ImpliedModifiers
	params := map[string]any{
		"type":                  eventType,
		"key":                   spec.Key,
		"code":                  spec.Code,
		"windowsVirtualKeyCode": spec.WindowsVirtualKeyCode,
		"nativeVirtualKeyCode":  spec.NativeVirtualKeyCode,
		"modifiers":             modifiers,
	}
	if autoRepeat {
		params["autoRepeat"] = true
	}
	if eventType == "keyDown" && spec.Text != "" {
		params["text"] = spec.Text
		params["unmodifiedText"] = spec.Text
	}
	_, err := e.disp.SendCDP(ctx, cdpSessionID, "Input.dispatchKeyEvent", params)
	return err
}

func (e *Engine) dispatchMouseEvent(ctx context.Context, cdpSessionID, eventType string, x, y float64, button string, buttonsMask, clickCount, modifiers int) error {
	params := map[string]any{
		"type":       eventType,
		"x":          x,
		"y":          y,
		"button":     button,
		"buttons":    buttonsMask,
		"clickCount": clickCount,
		"modifiers":  modifiers,
	}
	_, err := e.disp.SendCDP(ctx, cdpSessionID, "Input.dispatchMouseEvent", params)
	return err
}

// MouseMove moves the pointer from its current location to (x, y), optionally interpolating steps over durationMs.
func (e *Engine) MouseMove(ctx context.Context, tab TabRef, x, y float64, steps, durationMs int) error {
	if steps <= 0 {
		steps = 1
	}
	st := e.stateFor(tab.TabID)
	st.mu.Lock()
	startX, startY := st.mouseX, st.mouseY
	btnMask := st.buttonsMask
	mods := st.currentModifiers()
	st.mu.Unlock()

	activeBtn := ButtonNone
	if btnMask&1 != 0 {
		activeBtn = ButtonLeft
	} else if btnMask&2 != 0 {
		activeBtn = ButtonRight
	} else if btnMask&4 != 0 {
		activeBtn = ButtonMiddle
	}

	stepDelay := time.Duration(0)
	if durationMs > 0 && steps > 1 {
		stepDelay = time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	}

	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		nx := startX + (x-startX)*t
		ny := startY + (y-startY)*t

		st.mu.Lock()
		st.mouseX = nx
		st.mouseY = ny
		btnMask = st.buttonsMask
		mods = st.currentModifiers()
		st.mu.Unlock()

		if err := e.dispatchMouseEvent(ctx, tab.CDPSessionID, "mouseMoved", nx, ny, activeBtn, btnMask, 0, mods); err != nil {
			return err
		}
		if stepDelay > 0 && i < steps {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(stepDelay):
			}
		}
	}
	return nil
}

// MouseDown presses a mouse button (optionally moving to x, y first if hasXY is true).
func (e *Engine) MouseDown(ctx context.Context, tab TabRef, button string, hasXY bool, x, y float64, clickCount int) error {
	btn := normalizeButton(button)
	if clickCount <= 0 {
		clickCount = 1
	}
	if hasXY {
		if err := e.MouseMove(ctx, tab, x, y, 1, 0); err != nil {
			return err
		}
	}
	st := e.stateFor(tab.TabID)
	st.mu.Lock()
	st.buttonsMask |= buttonBit(btn)
	curX, curY := st.mouseX, st.mouseY
	btnMask := st.buttonsMask
	mods := st.currentModifiers()
	st.mu.Unlock()

	return e.dispatchMouseEvent(ctx, tab.CDPSessionID, "mousePressed", curX, curY, btn, btnMask, clickCount, mods)
}

// MouseUp releases a mouse button (optionally moving to x, y first if hasXY is true).
func (e *Engine) MouseUp(ctx context.Context, tab TabRef, button string, hasXY bool, x, y float64, clickCount int) error {
	btn := normalizeButton(button)
	if clickCount <= 0 {
		clickCount = 1
	}
	if hasXY {
		if err := e.MouseMove(ctx, tab, x, y, 1, 0); err != nil {
			return err
		}
	}
	st := e.stateFor(tab.TabID)
	st.mu.Lock()
	st.buttonsMask &^= buttonBit(btn)
	curX, curY := st.mouseX, st.mouseY
	btnMask := st.buttonsMask
	mods := st.currentModifiers()
	st.mu.Unlock()

	return e.dispatchMouseEvent(ctx, tab.CDPSessionID, "mouseReleased", curX, curY, btn, btnMask, clickCount, mods)
}

// MouseClick performs move -> press -> hold -> release. Without holdMs, it is a tap.
func (e *Engine) MouseClick(ctx context.Context, tab TabRef, x, y float64, button string, clickCount, holdMs int) error {
	return e.mouseClick(ctx, tab, x, y, button, clickCount, holdMs, tapTime)
}

func (e *Engine) mouseClick(ctx context.Context, tab TabRef, x, y float64, button string, clickCount, holdMs int, tap time.Duration) error {
	hold := time.Duration(holdMs) * time.Millisecond
	if holdMs <= 0 {
		hold = tap
	}
	if clickCount <= 0 {
		clickCount = 1
	}
	if err := e.MouseMove(ctx, tab, x, y, 1, 0); err != nil {
		return err
	}
	for i := 1; i <= clickCount; i++ {
		if err := e.MouseDown(ctx, tab, button, false, 0, 0, i); err != nil {
			return err
		}
		if i == clickCount {
			if err := sleepCtx(ctx, hold); err != nil {
				_ = e.MouseUp(context.Background(), tab, button, false, 0, 0, i)
				return err
			}
		}
		if err := e.MouseUp(ctx, tab, button, false, 0, 0, i); err != nil {
			return err
		}
	}
	return nil
}

// MouseWheel dispatches scroll wheel deltas at (x, y) over steps.
func (e *Engine) MouseWheel(ctx context.Context, tab TabRef, x, y, deltaX, deltaY float64, steps int) error {
	if steps <= 0 {
		steps = 1
	}
	st := e.stateFor(tab.TabID)
	st.mu.Lock()
	mods := st.currentModifiers()
	st.mu.Unlock()

	stepDX := deltaX / float64(steps)
	stepDY := deltaY / float64(steps)
	for i := 0; i < steps; i++ {
		_, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":      "mouseWheel",
			"x":         x,
			"y":         y,
			"deltaX":    stepDX,
			"deltaY":    stepDY,
			"modifiers": mods,
		})
		if err != nil {
			return err
		}
	}
	return nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

func clampInt(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

// ParseDragSpeed parses a speed preset ("slow", "normal"/"medium", "fast", "instant")
// or numeric pixels-per-second value into px/s and an instant flag.
func ParseDragSpeed(raw any) (pxPerSec float64, instant bool, err error) {
	if raw == nil {
		return 0, false, nil
	}
	switch v := raw.(type) {
	case string:
		s := strings.ToLower(strings.TrimSpace(v))
		switch s {
		case "":
			return 0, false, nil
		case "slow":
			return 250, false, nil
		case "normal", "medium":
			return 600, false, nil
		case "fast":
			return 1400, false, nil
		case "instant":
			return 0, true, nil
		default:
			return 0, false, fmt.Errorf("unsupported drag speed %q (expected slow, normal, fast, instant, or positive px/s)", v)
		}
	case float64:
		if v < 0 {
			return 0, false, fmt.Errorf("drag speed must be >= 0, got %v", v)
		}
		return v, false, nil
	case float32:
		if v < 0 {
			return 0, false, fmt.Errorf("drag speed must be >= 0, got %v", v)
		}
		return float64(v), false, nil
	case int:
		if v < 0 {
			return 0, false, fmt.Errorf("drag speed must be >= 0, got %d", v)
		}
		return float64(v), false, nil
	case int64:
		if v < 0 {
			return 0, false, fmt.Errorf("drag speed must be >= 0, got %d", v)
		}
		return float64(v), false, nil
	case json.Number:
		f, nerr := v.Float64()
		if nerr != nil {
			return 0, false, fmt.Errorf("invalid drag speed %v: %w", raw, nerr)
		}
		if f < 0 {
			return 0, false, fmt.Errorf("drag speed must be >= 0, got %v", f)
		}
		return f, false, nil
	default:
		return 0, false, fmt.Errorf("unsupported drag speed type %T", raw)
	}
}

// DragOptions configures DragAndDrop behavior and timing.
type DragOptions struct {
	StartX        float64
	StartY        float64
	EndX          float64
	EndY          float64
	Mode          string // "auto" | "pointer" | "html5"
	Steps         int
	DurationMs    int
	Speed         string  // "slow" | "normal" | "medium" | "fast" | "instant"
	SpeedPxPerSec float64 // numeric speed override in pixels per second
	StepDelayMs   int     // explicit per-step delay in milliseconds
	Files         []string
}

// ResolveDragTiming computes smooth, distance-aware step count, duration, and per-step delay.
func ResolveDragTiming(distancePx float64, opts DragOptions) (steps int, durationMs int, stepDelay time.Duration, err error) {
	if opts.SpeedPxPerSec < 0 {
		return 0, 0, 0, fmt.Errorf("speed_px_per_sec must be >= 0, got %v", opts.SpeedPxPerSec)
	}
	if opts.StepDelayMs < 0 {
		return 0, 0, 0, fmt.Errorf("step_delay_ms must be >= 0, got %d", opts.StepDelayMs)
	}

	pxPerSec := opts.SpeedPxPerSec
	instant := false
	if opts.Speed != "" {
		sp, inst, perr := ParseDragSpeed(opts.Speed)
		if perr != nil {
			return 0, 0, 0, perr
		}
		instant = inst
		if pxPerSec == 0 && sp > 0 {
			pxPerSec = sp
		}
	}

	if instant {
		steps = max(opts.Steps, 2)
		return steps, 0, 0, nil
	}

	steps = opts.Steps
	switch {
	case pxPerSec > 0:
		if distancePx > 0 {
			durationMs = clampInt(int(math.Round((distancePx/pxPerSec)*1000.0)), 40, 30000)
		} else {
			durationMs = 40
		}
	case opts.StepDelayMs > 0 && opts.DurationMs <= 0:
		if steps <= 0 {
			steps = clampInt(int(math.Ceil(distancePx/16.0)), 8, 120)
		}
		durationMs = steps * opts.StepDelayMs
	case opts.DurationMs > 0:
		durationMs = opts.DurationMs
	default:
		durationMs = 150
		if distancePx > 0 {
			if d := int(math.Round((distancePx / 600.0) * 1000.0)); d > durationMs {
				durationMs = clampInt(d, 150, 30000)
			}
		}
	}

	if steps <= 0 {
		if durationMs > 0 {
			byTime := int(math.Ceil(float64(durationMs) / 16.0))
			byDist := int(math.Ceil(distancePx / 16.0))
			steps = clampInt(max(byTime, byDist), 8, 120)
		} else {
			steps = 2
		}
	}

	if opts.StepDelayMs > 0 {
		stepDelay = time.Duration(opts.StepDelayMs) * time.Millisecond
	} else if durationMs > 0 && steps > 0 {
		stepDelay = time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	}
	return steps, durationMs, stepDelay, nil
}

// DragAndDrop executes either pointer drag, HTML5 DnD (via Input.setInterceptDrags + dispatchDragEvent), or local file drop.
func (e *Engine) DragAndDrop(ctx context.Context, tab TabRef, opts DragOptions) (string, error) {
	dist := math.Hypot(opts.EndX-opts.StartX, opts.EndY-opts.StartY)
	steps, durationMs, stepDelay, err := ResolveDragTiming(dist, opts)
	if err != nil {
		return "", err
	}
	opts.Steps = steps
	opts.DurationMs = durationMs

	mode := strings.ToLower(strings.TrimSpace(opts.Mode))
	if mode == "" {
		mode = "auto"
	}

	// External file drop skips pointer start and dispatches dragEnter -> dragOver -> drop directly with file paths.
	if len(opts.Files) > 0 {
		dragData := map[string]any{
			"items":              []any{},
			"files":              opts.Files,
			"dragOperationsMask": 1, // copy
		}
		if err := e.dispatchHTML5DropSequence(ctx, tab.CDPSessionID, opts.StartX, opts.StartY, opts.EndX, opts.EndY, opts.Steps, stepDelay, dragData); err != nil {
			return "", err
		}
		return "files", nil
	}

	if mode == "pointer" {
		if err := e.pointerDrag(ctx, tab, opts, stepDelay); err != nil {
			return "", err
		}
		return "pointer", nil
	}

	// "auto" or "html5": enable drag interception so HTML5 draggable elements yield real DragData.
	interceptedCh := make(chan json.RawMessage, 1)
	unsub := e.disp.SubscribeCDPEvents(func(method, sessionID string, params json.RawMessage) {
		if method == "Input.dragIntercepted" && (sessionID == "" || sessionID == tab.CDPSessionID) {
			select {
			case interceptedCh <- params:
			default:
			}
		}
	})
	defer unsub()

	_, err = e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.setInterceptDrags", map[string]any{"enabled": true})
	if err == nil {
		defer func() {
			_, _ = e.disp.SendCDP(context.Background(), tab.CDPSessionID, "Input.setInterceptDrags", map[string]any{"enabled": false})
		}()
	}

	if err := e.MouseMove(ctx, tab, opts.StartX, opts.StartY, 1, 0); err != nil {
		return "", err
	}
	if err := e.MouseDown(ctx, tab, ButtonLeft, false, 0, 0, 1); err != nil {
		return "", err
	}
	if opts.DurationMs >= 100 {
		if err := sleepCtx(ctx, 15*time.Millisecond); err != nil {
			_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
			return "", err
		}
	}

	for i := 1; i <= opts.Steps; i++ {
		select {
		case raw := <-interceptedCh:
			// Chromium intercepted an HTML5 dragstart! Release pointer state cleanly and drive HTML5 drag events.
			st := e.stateFor(tab.TabID)
			st.mu.Lock()
			st.buttonsMask &^= buttonBit(ButtonLeft)
			st.mu.Unlock()

			var payload struct {
				Data json.RawMessage `json:"data"`
			}
			if err := json.Unmarshal(raw, &payload); err != nil || len(payload.Data) == 0 {
				return "", errors.New("invalid Input.dragIntercepted payload")
			}
			if err := e.dispatchHTML5DropSequence(ctx, tab.CDPSessionID, opts.StartX, opts.StartY, opts.EndX, opts.EndY, opts.Steps, stepDelay, payload.Data); err != nil {
				return "", err
			}
			return "html5", nil
		default:
		}

		t := float64(i) / float64(opts.Steps)
		nx := opts.StartX + (opts.EndX-opts.StartX)*t
		ny := opts.StartY + (opts.EndY-opts.StartY)*t
		if err := e.MouseMove(ctx, tab, nx, ny, 1, 0); err != nil {
			_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
			return "", err
		}
		if stepDelay > 0 && i < opts.Steps {
			if err := sleepCtx(ctx, stepDelay); err != nil {
				_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
				return "", err
			}
		}
	}

	// Give Chromium one brief tick in case dragIntercepted arrived on the final move.
	if mode == "html5" {
		select {
		case raw := <-interceptedCh:
			st := e.stateFor(tab.TabID)
			st.mu.Lock()
			st.buttonsMask &^= buttonBit(ButtonLeft)
			st.mu.Unlock()
			var payload struct {
				Data json.RawMessage `json:"data"`
			}
			if json.Unmarshal(raw, &payload) == nil && len(payload.Data) > 0 {
				if err := e.dispatchHTML5DropSequence(ctx, tab.CDPSessionID, opts.StartX, opts.StartY, opts.EndX, opts.EndY, opts.Steps, stepDelay, payload.Data); err != nil {
					return "", err
				}
				return "html5", nil
			}
		case <-time.After(40 * time.Millisecond):
		}
		_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
		return "", errors.New("html5 drag requested but target did not start a draggable HTML5 drag")
	}

	if opts.DurationMs >= 100 {
		if err := sleepCtx(ctx, 15*time.Millisecond); err != nil {
			_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
			return "", err
		}
	}
	if err := e.MouseUp(ctx, tab, ButtonLeft, false, 0, 0, 1); err != nil {
		return "", err
	}
	return "pointer", nil
}

func (e *Engine) pointerDrag(ctx context.Context, tab TabRef, opts DragOptions, stepDelay time.Duration) error {
	if err := e.MouseMove(ctx, tab, opts.StartX, opts.StartY, 1, 0); err != nil {
		return err
	}
	if err := e.MouseDown(ctx, tab, ButtonLeft, false, 0, 0, 1); err != nil {
		return err
	}
	if opts.DurationMs >= 100 {
		if err := sleepCtx(ctx, 15*time.Millisecond); err != nil {
			_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
			return err
		}
	}
	for i := 1; i <= opts.Steps; i++ {
		t := float64(i) / float64(opts.Steps)
		nx := opts.StartX + (opts.EndX-opts.StartX)*t
		ny := opts.StartY + (opts.EndY-opts.StartY)*t
		if err := e.MouseMove(ctx, tab, nx, ny, 1, 0); err != nil {
			_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
			return err
		}
		if stepDelay > 0 && i < opts.Steps {
			if err := sleepCtx(ctx, stepDelay); err != nil {
				_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
				return err
			}
		}
	}
	if opts.DurationMs >= 100 {
		if err := sleepCtx(ctx, 15*time.Millisecond); err != nil {
			_ = e.MouseUp(context.Background(), tab, ButtonLeft, false, 0, 0, 1)
			return err
		}
	}
	return e.MouseUp(ctx, tab, ButtonLeft, false, 0, 0, 1)
}

func (e *Engine) dispatchHTML5DropSequence(ctx context.Context, cdpSessionID string, startX, startY, endX, endY float64, steps int, stepDelay time.Duration, data any) error {
	if _, err := e.disp.SendCDP(ctx, cdpSessionID, "Input.dispatchDragEvent", map[string]any{
		"type": "dragEnter",
		"x":    endX,
		"y":    endY,
		"data": data,
	}); err != nil {
		return fmt.Errorf("dragEnter: %w", err)
	}

	if steps < 2 {
		steps = 2
	}
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		nx := startX + (endX-startX)*t
		ny := startY + (endY-startY)*t
		if _, err := e.disp.SendCDP(ctx, cdpSessionID, "Input.dispatchDragEvent", map[string]any{
			"type": "dragOver",
			"x":    nx,
			"y":    ny,
			"data": data,
		}); err != nil {
			return fmt.Errorf("dragOver: %w", err)
		}
		if stepDelay > 0 && i < steps {
			if err := sleepCtx(ctx, stepDelay); err != nil {
				return err
			}
		}
	}
	if _, err := e.disp.SendCDP(ctx, cdpSessionID, "Input.dispatchDragEvent", map[string]any{
		"type": "drop",
		"x":    endX,
		"y":    endY,
		"data": data,
	}); err != nil {
		return fmt.Errorf("drop: %w", err)
	}
	return nil
}

// MouseMoveRelative dispatches relative mouse movement deltas (dx, dy) for Pointer Lock / 3D games.
func (e *Engine) MouseMoveRelative(ctx context.Context, tab TabRef, dx, dy float64, steps, durationMs int) error {
	if steps <= 0 {
		steps = 1
	}
	// Chromium moves by whole pixels, so each step makes up for what the earlier ones rounded.
	step := func(total float64, i int) float64 {
		return math.Round(total*float64(i+1)/float64(steps)) - math.Round(total*float64(i)/float64(steps))
	}
	stepDelay := time.Duration(0)
	if durationMs > 0 && steps > 1 {
		stepDelay = time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	}
	for i := 0; i < steps; i++ {
		if err := e.disp.RelativeMouseMove(ctx, tab.TargetID, step(dx, i), step(dy, i)); err != nil {
			return err
		}
		if stepDelay > 0 && i < steps-1 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(stepDelay):
			}
		}
	}
	return nil
}

// TouchTap dispatches touchStart + touchEnd at (x, y).
func (e *Engine) TouchTap(ctx context.Context, tab TabRef, x, y float64) error {
	if _, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
		"type": "touchStart",
		"touchPoints": []map[string]any{
			{"x": x, "y": y, "id": 0},
		},
	}); err != nil {
		return err
	}
	if sleepCtx(ctx, tapTime) != nil {
		ctx = context.WithoutCancel(ctx) // Lift the finger anyway.
	}
	_, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
		"type":        "touchEnd",
		"touchPoints": []map[string]any{},
	})
	return err
}

// TouchSwipe dispatches a smooth single-finger swipe from (startX, startY) to (endX, endY).
func (e *Engine) TouchSwipe(ctx context.Context, tab TabRef, startX, startY, endX, endY float64, steps, durationMs int) error {
	if steps <= 0 {
		steps = 8
	}
	if _, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
		"type": "touchStart",
		"touchPoints": []map[string]any{
			{"x": startX, "y": startY, "id": 0},
		},
	}); err != nil {
		return err
	}
	stepDelay := time.Duration(0)
	if durationMs > 0 {
		stepDelay = time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	}
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		nx := startX + (endX-startX)*t
		ny := startY + (endY-startY)*t
		if _, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
			"type": "touchMove",
			"touchPoints": []map[string]any{
				{"x": nx, "y": ny, "id": 0},
			},
		}); err != nil {
			return err
		}
		if stepDelay > 0 && i < steps {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(stepDelay):
			}
		}
	}
	_, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
		"type":        "touchEnd",
		"touchPoints": []map[string]any{},
	})
	return err
}

// TouchPinch dispatches a two-finger pinch gesture centered at (cx, cy).
func (e *Engine) TouchPinch(ctx context.Context, tab TabRef, cx, cy, startDist, endDist float64, steps, durationMs int) error {
	if steps <= 0 {
		steps = 8
	}
	halfStart := startDist / 2.0
	if _, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
		"type": "touchStart",
		"touchPoints": []map[string]any{
			{"x": cx - halfStart, "y": cy, "id": 0},
			{"x": cx + halfStart, "y": cy, "id": 1},
		},
	}); err != nil {
		return err
	}
	stepDelay := time.Duration(0)
	if durationMs > 0 {
		stepDelay = time.Duration(durationMs) * time.Millisecond / time.Duration(steps)
	}
	for i := 1; i <= steps; i++ {
		t := float64(i) / float64(steps)
		half := (startDist + (endDist-startDist)*t) / 2.0
		if _, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
			"type": "touchMove",
			"touchPoints": []map[string]any{
				{"x": math.Round(cx - half), "y": cy, "id": 0},
				{"x": math.Round(cx + half), "y": cy, "id": 1},
			},
		}); err != nil {
			return err
		}
		if stepDelay > 0 && i < steps {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(stepDelay):
			}
		}
	}
	_, err := e.disp.SendCDP(ctx, tab.CDPSessionID, "Input.dispatchTouchEvent", map[string]any{
		"type":        "touchEnd",
		"touchPoints": []map[string]any{},
	})
	return err
}

// SequenceStep defines one action in a millisecond-timed ExecuteSequence timeline.
type SequenceStep struct {
	AtMs       *int     `json:"at_ms,omitempty"`
	Type       string   `json:"type"` // key_down, key_up, key_press, mouse_move, mouse_down, mouse_up, mouse_click, mouse_wheel, drag_and_drop, mouse_move_relative, wait
	Key        string   `json:"key,omitempty"`
	Modifiers  []string `json:"modifiers,omitempty"`
	HoldMs     int      `json:"hold_ms,omitempty"`
	RepeatMs   *int     `json:"repeat_ms,omitempty"`
	X          float64  `json:"x,omitempty"`
	Y          float64  `json:"y,omitempty"`
	StartX     float64  `json:"start_x,omitempty"`
	StartY     float64  `json:"start_y,omitempty"`
	EndX       float64  `json:"end_x,omitempty"`
	EndY       float64  `json:"end_y,omitempty"`
	DX         float64  `json:"dx,omitempty"`
	DY         float64  `json:"dy,omitempty"`
	DeltaX     float64  `json:"delta_x,omitempty"`
	DeltaY     float64  `json:"delta_y,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Files      []string `json:"files,omitempty"`
	HasXY      bool     `json:"has_xy,omitempty"`
	CoordUnit  string   `json:"coord_unit,omitempty"`
	Button     string   `json:"button,omitempty"`
	ClickCount int      `json:"click_count,omitempty"`
	Steps         int      `json:"steps,omitempty"`
	DurationMs    int      `json:"duration_ms,omitempty"`
	Speed         any      `json:"speed,omitempty"`
	SpeedPxPerSec float64  `json:"speed_px_per_sec,omitempty"`
	StepDelayMs   int      `json:"step_delay_ms,omitempty"`
}

// ExecuteSequence runs a timeline of key/mouse steps cleanly inside Go, releasing any keys pressed by the sequence on error.
func (e *Engine) ExecuteSequence(ctx context.Context, tab TabRef, steps []SequenceStep, viewportW, viewportH float64) error {
	start := time.Now()
	for i, step := range steps {
		repeatMs := 0
		if step.RepeatMs != nil {
			repeatMs = *step.RepeatMs
		} else if strings.EqualFold(strings.TrimSpace(step.Type), "key_down") {
			repeatMs = KeyboardRepeat
		}
		if step.AtMs != nil {
			target := start.Add(time.Duration(*step.AtMs) * time.Millisecond)
			if wait := time.Until(target); wait > 0 {
				select {
				case <-ctx.Done():
					_, _ = e.ReleaseAllKeys(context.Background(), tab)
					return ctx.Err()
				case <-time.After(wait):
				}
			}
		}

		// Taps make neither typing slow nor a step with a time of its own late.
		tap := tapTime
		if i+1 < len(steps) {
			if next := steps[i+1]; next.AtMs != nil {
				tap = min(tap, max(0, time.Until(start.Add(time.Duration(*next.AtMs)*time.Millisecond))))
			} else if strings.EqualFold(strings.TrimSpace(next.Type), "key_press") {
				tap = 0
			}
		}

		var err error
		switch strings.ToLower(strings.TrimSpace(step.Type)) {
		case "wait":
			if step.DurationMs > 0 {
				select {
				case <-ctx.Done():
					_, _ = e.ReleaseAllKeys(context.Background(), tab)
					return ctx.Err()
				case <-time.After(time.Duration(step.DurationMs) * time.Millisecond):
				}
			}
		case "key_down":
			err = e.KeyDown(ctx, tab, step.Key, step.Modifiers, repeatMs)
		case "key_up":
			err = e.KeyUp(ctx, tab, step.Key)
		case "key_press":
			err = e.keyPress(ctx, tab, step.Key, step.Modifiers, step.HoldMs, repeatMs, tap)
		case "mouse_move":
			x, y, rerr := ResolveCoords(step.X, step.Y, step.CoordUnit, viewportW, viewportH)
			if rerr != nil {
				err = rerr
			} else {
				err = e.MouseMove(ctx, tab, x, y, step.Steps, step.DurationMs)
			}
		case "mouse_down":
			x, y := step.X, step.Y
			hasXY := step.HasXY || step.X != 0 || step.Y != 0
			if hasXY {
				var rerr error
				x, y, rerr = ResolveCoords(step.X, step.Y, step.CoordUnit, viewportW, viewportH)
				if rerr != nil {
					err = rerr
					break
				}
			}
			err = e.MouseDown(ctx, tab, step.Button, hasXY, x, y, step.ClickCount)
		case "mouse_up":
			x, y := step.X, step.Y
			hasXY := step.HasXY || step.X != 0 || step.Y != 0
			if hasXY {
				var rerr error
				x, y, rerr = ResolveCoords(step.X, step.Y, step.CoordUnit, viewportW, viewportH)
				if rerr != nil {
					err = rerr
					break
				}
			}
			err = e.MouseUp(ctx, tab, step.Button, hasXY, x, y, step.ClickCount)
		case "mouse_click":
			x, y, rerr := ResolveCoords(step.X, step.Y, step.CoordUnit, viewportW, viewportH)
			if rerr != nil {
				err = rerr
			} else {
				err = e.mouseClick(ctx, tab, x, y, step.Button, step.ClickCount, step.HoldMs, tap)
			}
		case "mouse_wheel", "wheel":
			x, y, rerr := ResolveCoords(step.X, step.Y, step.CoordUnit, viewportW, viewportH)
			if rerr != nil {
				err = rerr
			} else {
				err = e.MouseWheel(ctx, tab, x, y, step.DeltaX, step.DeltaY, step.Steps)
			}
		case "drag_and_drop", "drag":
			sx, sy, rerr := ResolveCoords(step.StartX, step.StartY, step.CoordUnit, viewportW, viewportH)
			if rerr != nil {
				err = rerr
				break
			}
			ex, ey, rerr := ResolveCoords(step.EndX, step.EndY, step.CoordUnit, viewportW, viewportH)
			if rerr != nil {
				err = rerr
				break
			}
			speedPx := step.SpeedPxPerSec
			var speedName string
			if step.Speed != nil {
				sp, inst, serr := ParseDragSpeed(step.Speed)
				if serr != nil {
					err = serr
					break
				}
				if inst {
					speedName = "instant"
				} else if speedPx == 0 && sp > 0 {
					speedPx = sp
				}
			}
			_, err = e.DragAndDrop(ctx, tab, DragOptions{
				Mode:          step.Mode,
				StartX:        sx,
				StartY:        sy,
				EndX:          ex,
				EndY:          ey,
				Steps:         step.Steps,
				DurationMs:    step.DurationMs,
				Speed:         speedName,
				SpeedPxPerSec: speedPx,
				StepDelayMs:   step.StepDelayMs,
				Files:         step.Files,
			})
		case "mouse_move_relative":
			err = e.MouseMoveRelative(ctx, tab, step.DX, step.DY, step.Steps, step.DurationMs)
		default:
			err = fmt.Errorf("unknown sequence step[%d] type %q", i, step.Type)
		}
		if err != nil {
			_, _ = e.ReleaseAllKeys(context.Background(), tab)
			return err
		}
	}
	return nil
}
