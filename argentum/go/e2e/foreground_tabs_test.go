package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

type fgProbeSnapshot struct {
	VisibilityState   string  `json:"visibilityState"`
	Hidden            bool    `json:"hidden"`
	HasFocus          bool    `json:"hasFocus"`
	RafCount          int     `json:"rafCount"`
	IntervalTicks     int     `json:"intervalTicks"`
	AvgIntervalMs     float64 `json:"avgIntervalMs"`
	MaxIntervalMs     float64 `json:"maxIntervalMs"`
	VisibilityChanges int     `json:"visibilityChanges"`
	BlurEvents        int     `json:"blurEvents"`
	FocusEvents       int     `json:"focusEvents"`
	Clicks            int     `json:"clicks"`
	InputValue        string  `json:"inputValue"`
}

type probePoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

func waitForFGProbe(t *testing.T, ctx context.Context, page *cdp.Page) {
	t.Helper()
	if _, err := page.WaitForDetectionResult(ctx, 15*time.Second); err != nil {
		t.Fatalf("wait initial detection result: %v", err)
	}
	raw, err := page.Evaluate(ctx, `Boolean(window.__FG_PROBE__)`)
	if err != nil {
		t.Fatalf("check __FG_PROBE__: %v", err)
	}
	if string(raw) != "true" {
		t.Fatalf("expected __FG_PROBE__ to exist, got %s", string(raw))
	}
}

func readFGSnapshot(t *testing.T, ctx context.Context, page *cdp.Page) fgProbeSnapshot {
	t.Helper()
	raw, err := page.Evaluate(ctx, `window.__FG_PROBE__.snapshot()`)
	if err != nil {
		t.Fatalf("evaluate snapshot: %v", err)
	}
	var snap fgProbeSnapshot
	if err := json.Unmarshal(raw, &snap); err != nil {
		t.Fatalf("unmarshal snapshot (%s): %v", string(raw), err)
	}
	return snap
}

func readProbePoint(t *testing.T, ctx context.Context, page *cdp.Page, method string) probePoint {
	t.Helper()
	raw, err := page.Evaluate(ctx, fmt.Sprintf("window.__FG_PROBE__.%s()", method))
	if err != nil {
		t.Fatalf("evaluate %s: %v", method, err)
	}
	var pt probePoint
	if err := json.Unmarshal(raw, &pt); err != nil {
		t.Fatalf("unmarshal point (%s): %v", string(raw), err)
	}
	return pt
}

func TestForegroundTabs_BackgroundTabsStayActive(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	bin := resolveBrowserBinary(t)
	browser := launchBinary(t, bin, nil, false, 25*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	const tabCount = 5
	tabs := make([]*cdp.Page, tabCount)
	pageURL := srv.URL + "/sites/foreground-tabs"
	for i := 0; i < tabCount; i++ {
		p, err := browser.NewPage(ctx, false)
		if err != nil {
			t.Fatalf("NewPage(%d): %v", i, err)
		}
		if err := p.Navigate(ctx, pageURL); err != nil {
			t.Fatalf("Navigate(%d): %v", i, err)
		}
		waitForFGProbe(t, ctx, p)
		tabs[i] = p
	}

	// Switch foreground focus to the last tab so tabs[0..3] sit in the background.
	if err := browser.ActivateTarget(ctx, tabs[tabCount-1].TargetID()); err != nil {
		t.Fatalf("ActivateTarget(last): %v", err)
	}
	if err := tabs[tabCount-1].BringToFront(ctx); err != nil {
		t.Fatalf("BringToFront(last): %v", err)
	}

	time.Sleep(200 * time.Millisecond)

	for i := 0; i < tabCount-1; i++ {
		if _, err := tabs[i].Evaluate(ctx, `window.__FG_PROBE__.reset()`); err != nil {
			t.Fatalf("reset tab %d: %v", i, err)
		}
	}

	time.Sleep(1200 * time.Millisecond)

	// Dispatch input and capture screenshot on background tab 0 without activating it.
	btnPt := readProbePoint(t, ctx, tabs[0], "buttonCenter")
	if err := tabs[0].DispatchClick(ctx, btnPt.X, btnPt.Y); err != nil {
		t.Fatalf("DispatchClick button on background tab 0: %v", err)
	}
	inpPt := readProbePoint(t, ctx, tabs[0], "inputCenter")
	if err := tabs[0].DispatchClick(ctx, inpPt.X, inpPt.Y); err != nil {
		t.Fatalf("DispatchClick input on background tab 0: %v", err)
	}
	if err := tabs[0].DispatchText(ctx, "argentum-bg"); err != nil {
		t.Fatalf("DispatchText on background tab 0: %v", err)
	}

	png, err := tabs[0].CaptureScreenshot(ctx)
	if err != nil {
		t.Fatalf("CaptureScreenshot on background tab 0: %v", err)
	}
	pngMagic := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n'}
	if len(png) < 1024 || !bytes.HasPrefix(png, pngMagic) {
		t.Fatalf("invalid screenshot from background tab 0: len=%d", len(png))
	}

	for i := 0; i < tabCount-1; i++ {
		snap := readFGSnapshot(t, ctx, tabs[i])
		t.Run(fmt.Sprintf("background_tab_%d", i), func(t *testing.T) {
			if snap.VisibilityState != "visible" || snap.Hidden {
				t.Errorf("visibilityState=%q hidden=%v, want visible/false", snap.VisibilityState, snap.Hidden)
			}
			if snap.VisibilityChanges != 0 {
				t.Errorf("visibilityChanges=%d, want 0", snap.VisibilityChanges)
			}
			if !snap.HasFocus || snap.BlurEvents != 0 {
				t.Errorf("hasFocus=%v blurEvents=%d, want true/0", snap.HasFocus, snap.BlurEvents)
			}
			if snap.RafCount < 15 {
				t.Errorf("rafCount=%d, want >= 15 (background rAF stopped/throttled)", snap.RafCount)
			}
			if snap.IntervalTicks < 8 || snap.AvgIntervalMs <= 0 || snap.AvgIntervalMs >= 200 {
				t.Errorf("intervalTicks=%d avgIntervalMs=%.1f maxIntervalMs=%.1f, want >=8 ticks and avg < 200ms", snap.IntervalTicks, snap.AvgIntervalMs, snap.MaxIntervalMs)
			}
			if i == 0 {
				if snap.Clicks < 1 || snap.InputValue != "argentum-bg" {
					t.Errorf("background input failed: clicks=%d inputValue=%q", snap.Clicks, snap.InputValue)
				}
			}
		})
	}
}

func TestForegroundTabs_DisableSwitchRestoresChromiumDefault(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	bin := resolveBrowserBinary(t)
	browser := launchBinaryWithArgs(t, bin, nil, []string{"--disable-all-tabs-foreground"}, false, 25*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	pageURL := srv.URL + "/sites/foreground-tabs"
	p0, err := browser.NewPage(ctx, false)
	if err != nil {
		t.Fatalf("NewPage(0): %v", err)
	}
	if err := p0.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(0): %v", err)
	}
	waitForFGProbe(t, ctx, p0)

	p1, err := browser.NewPage(ctx, false)
	if err != nil {
		t.Fatalf("NewPage(1): %v", err)
	}
	if err := p1.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(1): %v", err)
	}
	waitForFGProbe(t, ctx, p1)

	if err := browser.ActivateTarget(ctx, p1.TargetID()); err != nil {
		t.Fatalf("ActivateTarget(1): %v", err)
	}
	if err := p1.BringToFront(ctx); err != nil {
		t.Fatalf("BringToFront(1): %v", err)
	}

	time.Sleep(300 * time.Millisecond)

	snap := readFGSnapshot(t, ctx, p0)
	if snap.VisibilityState != "hidden" || !snap.Hidden {
		t.Fatalf("with --disable-all-tabs-foreground, background tab visibilityState=%q hidden=%v, want hidden/true", snap.VisibilityState, snap.Hidden)
	}
}

func TestForegroundTabs_CDPActionsAndNewWindowWork(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	bin := resolveBrowserBinary(t)
	browser := launchBinary(t, bin, nil, false, 25*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
	defer cancel()

	pageURL := srv.URL + "/sites/foreground-tabs"
	p0, err := browser.NewPage(ctx, false)
	if err != nil {
		t.Fatalf("NewPage(0): %v", err)
	}
	if err := p0.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(0): %v", err)
	}
	waitForFGProbe(t, ctx, p0)

	p1, err := browser.NewPageInNewWindow(ctx, false)
	if err != nil {
		t.Fatalf("NewPageInNewWindow: %v", err)
	}
	if err := p1.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(1): %v", err)
	}
	waitForFGProbe(t, ctx, p1)

	if _, err := p0.Evaluate(ctx, `window.focus()`); err != nil {
		t.Fatalf("window.focus() failed: %v", err)
	}
	if err := p0.BringToFront(ctx); err != nil {
		t.Fatalf("BringToFront(0): %v", err)
	}
	if err := browser.ActivateTarget(ctx, p0.TargetID()); err != nil {
		t.Fatalf("ActivateTarget(0): %v", err)
	}

	time.Sleep(250 * time.Millisecond)

	for idx, p := range []*cdp.Page{p0, p1} {
		snap := readFGSnapshot(t, ctx, p)
		if snap.VisibilityState != "visible" || !snap.HasFocus {
			t.Errorf("tab %d visibilityState=%q hasFocus=%v, want visible/true", idx, snap.VisibilityState, snap.HasFocus)
		}
		png, err := p.CaptureScreenshot(ctx)
		if err != nil || len(png) < 1024 {
			t.Errorf("tab %d screenshot failed: len=%d err=%v", idx, len(png), err)
		}
	}
}

func TestForegroundTabs_SustainedBackgroundDOMMutationsDoNotCrash(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	bin := resolveBrowserBinary(t)
	browser := launchBinary(t, bin, nil, false, 25*time.Second)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	pageURL := srv.URL + "/sites/foreground-tabs"
	p0, err := browser.NewPage(ctx, false)
	if err != nil {
		t.Fatalf("NewPage(0): %v", err)
	}
	if err := p0.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(0): %v", err)
	}
	waitForFGProbe(t, ctx, p0)

	p1, err := browser.NewPage(ctx, false)
	if err != nil {
		t.Fatalf("NewPage(1): %v", err)
	}
	if err := p1.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(1): %v", err)
	}
	waitForFGProbe(t, ctx, p1)

	if err := browser.ActivateTarget(ctx, p1.TargetID()); err != nil {
		t.Fatalf("ActivateTarget(1): %v", err)
	}
	if err := p1.BringToFront(ctx); err != nil {
		t.Fatalf("BringToFront(1): %v", err)
	}

	if _, err := p0.Evaluate(ctx, `(() => {
		window.__mutCount = 0;
		window.__mutStop = false;
		const el = document.createElement('div');
		el.id = 'mut-stress';
		el.style.width = '120px';
		el.style.height = '40px';
		document.body.appendChild(el);
		const step = () => {
			if (window.__mutStop) return;
			window.__mutCount++;
			el.textContent = 'tick-' + window.__mutCount;
			el.style.backgroundColor = window.__mutCount % 2 === 0 ? '#1f6feb' : '#238636';
		};
		const rafLoop = () => {
			if (window.__mutStop) return;
			step();
			requestAnimationFrame(rafLoop);
		};
		requestAnimationFrame(rafLoop);
		window.__mutTimer = setInterval(step, 16);
		return true;
	})()`); err != nil {
		t.Fatalf("start DOM mutation stress loop: %v", err)
	}

	deadline := time.Now().Add(8 * time.Second)
	var count int
	for time.Now().Before(deadline) {
		raw, err := p0.Evaluate(ctx, `window.__mutCount`)
		if err != nil {
			t.Fatalf("background tab crashed or disconnected during DOM mutations: %v", err)
		}
		if err := json.Unmarshal(raw, &count); err != nil {
			t.Fatalf("unmarshal __mutCount (%s): %v", string(raw), err)
		}
		if count >= 80 {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if count < 80 {
		t.Fatalf("expected __mutCount >= 80, got %d", count)
	}

	if _, err := p0.Evaluate(ctx, `(() => {
		window.__mutStop = true;
		clearInterval(window.__mutTimer);
		return true;
	})()`); err != nil {
		t.Fatalf("stop DOM mutation loop: %v", err)
	}

	snap := readFGSnapshot(t, ctx, p0)
	if snap.VisibilityState != "visible" || !snap.HasFocus {
		t.Fatalf("p0 visibilityState=%q hasFocus=%v, want visible/true", snap.VisibilityState, snap.HasFocus)
	}
	png, err := p0.CaptureScreenshot(ctx)
	if err != nil || len(png) < 1024 {
		t.Fatalf("p0 screenshot failed: len=%d err=%v", len(png), err)
	}
}

func TestForegroundTabs_HeadlessHardwareGPUEnabledByDefault(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	bin := resolveBrowserBinary(t)
	pageURL := srv.URL + "/sites/foreground-tabs"

	t.Run("default_headless_hardware_gpu", func(t *testing.T) {
		var env []string
		if runtime.GOOS == "linux" {
			env = []string{"DISPLAY=", "WAYLAND_DISPLAY="}
		}
		browser := launchBinaryWithArgs(t, bin, env, nil, false, 25*time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		p, err := browser.NewPage(ctx, false)
		if err != nil {
			t.Fatalf("NewPage: %v", err)
		}
		if err := p.Navigate(ctx, pageURL); err != nil {
			t.Fatalf("Navigate: %v", err)
		}
		waitForFGProbe(t, ctx, p)

		if runtime.GOOS == "linux" {
			nodes, _ := filepath.Glob("/dev/dri/renderD*")
			if len(nodes) == 0 {
				t.Skip("no /dev/dri render node available for hardware WebGL assertion")
			}
		}

		raw, err := p.Evaluate(ctx, `(() => {
			const c = document.createElement("canvas");
			const gl = c.getContext("webgl2") || c.getContext("webgl");
			if (!gl) return { webgl2: false, renderer: "" };
			const ext = gl.getExtension("WEBGL_debug_renderer_info");
			const renderer = ext ? gl.getParameter(ext.UNMASKED_RENDERER_WEBGL) : gl.getParameter(gl.RENDERER);
			return { webgl2: Boolean(c.getContext("webgl2")), renderer: String(renderer || "") };
		})()`)
		if err != nil {
			t.Fatalf("evaluate WebGL: %v", err)
		}
		var res struct {
			WebGL2   bool   `json:"webgl2"`
			Renderer string `json:"renderer"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("unmarshal WebGL result (%s): %v", string(raw), err)
		}
		low := strings.ToLower(res.Renderer)
		if !res.WebGL2 || res.Renderer == "" || strings.Contains(low, "swiftshader") || strings.Contains(low, "llvmpipe") {
			t.Fatalf("expected hardware GPU WebGL2 by default in headless mode, got webgl2=%v renderer=%q", res.WebGL2, res.Renderer)
		}
	})

	t.Run("explicit_disable_gpu_honored", func(t *testing.T) {
		browser := launchBinaryWithArgs(t, bin, nil, []string{"--disable-gpu"}, false, 25*time.Second)
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		p, err := browser.NewPage(ctx, false)
		if err != nil {
			t.Fatalf("NewPage: %v", err)
		}
		if err := p.Navigate(ctx, pageURL); err != nil {
			t.Fatalf("Navigate: %v", err)
		}
		waitForFGProbe(t, ctx, p)

		raw, err := p.Evaluate(ctx, `document.createElement("canvas").getContext("webgl") === null`)
		if err != nil {
			t.Fatalf("evaluate WebGL with --disable-gpu: %v", err)
		}
		if string(raw) != "true" {
			t.Fatalf("expected WebGL context to be null with --disable-gpu, got %s", string(raw))
		}
	})
}
