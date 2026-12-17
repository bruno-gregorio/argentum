package e2e

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
)

const pointerLockPage = `<!doctype html><body style="margin:0">
<button style="position:absolute;left:300px;top:200px;width:100px;height:50px" onclick="document.body.requestPointerLock()">lock</button>
<script>
window.moves = 0;
addEventListener("mousemove", () => { if (document.pointerLockElement) moves++; });
</script>`

// TestForegroundTabs_PointerLockInEveryTab checks that a page can lock the pointer whichever tab is
// active, keeps it when another tab does the same, and sees no movement that nobody made.
func TestForegroundTabs_PointerLockInEveryTab(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(pointerLockPage))
	}))
	defer srv.Close()
	bin := resolveBrowserBinary(t)

	// Headless has no mouse. Chromium places it at 0,0, which is inside a window in that corner.
	for name, position := range map[string]string{"window_in_corner": "0,0", "window_elsewhere": "200,100"} {
		t.Run(name, func(t *testing.T) {
			browser := launchBinaryWithArgs(t, bin, nil, []string{"--window-position=" + position, "--window-size=1200,900"}, false, 25*time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
			defer cancel()
			eval := func(p *cdp.Page, expr string) string {
				t.Helper()
				raw, err := p.Evaluate(ctx, expr)
				if err != nil {
					t.Fatalf("%s: %v", expr, err)
				}
				return string(raw)
			}
			isLocked := func(p *cdp.Page, want string) bool {
				t.Helper()
				for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
					if eval(p, `!!document.pointerLockElement`) == want {
						return true
					}
				}
				return false
			}
			var tabs []*cdp.Page
			for range 3 {
				p, err := browser.NewPage(ctx, false)
				if err != nil {
					t.Fatal(err)
				}
				if err := p.Navigate(ctx, srv.URL); err != nil {
					t.Fatal(err)
				}
				for eval(p, `document.readyState`) != `"complete"` {
					time.Sleep(50 * time.Millisecond)
				}
				tabs = append(tabs, p)
			}
			if err := browser.ActivateTarget(ctx, tabs[2].TargetID()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(300 * time.Millisecond)

			for _, i := range []int{2, 0, 1} { // The active tab, then two in the background.
				if err := tabs[i].DispatchClick(ctx, 350, 225); err != nil {
					t.Fatal(err)
				}
				if !isLocked(tabs[i], "true") {
					t.Errorf("tab %d could not lock the pointer", i)
				}
			}
			if err := browser.ActivateTarget(ctx, tabs[0].TargetID()); err != nil {
				t.Fatal(err)
			}
			time.Sleep(500 * time.Millisecond)
			for i, p := range tabs {
				if got := eval(p, `!!document.pointerLockElement`); got != "true" {
					t.Errorf("tab %d lost the pointer lock to another tab", i)
				}
				if got := eval(p, `moves`); got != "0" {
					t.Errorf("tab %d received %s movements that nobody made", i, got)
				}
			}

			eval(tabs[1], `document.exitPointerLock()`)
			if !isLocked(tabs[1], "false") || !isLocked(tabs[0], "true") || !isLocked(tabs[2], "true") {
				t.Error("exitPointerLock must release the pointer of its own tab only")
			}
			for _, kind := range []string{"keyDown", "keyUp"} {
				if _, err := browser.Send(ctx, tabs[2].SessionID(), "Input.dispatchKeyEvent", map[string]any{
					"type": kind, "key": "Escape", "code": "Escape", "windowsVirtualKeyCode": 27,
				}); err != nil {
					t.Fatal(err)
				}
			}
			if !isLocked(tabs[2], "false") || !isLocked(tabs[0], "true") {
				t.Error("Escape must release the pointer of its own tab only")
			}
		})
	}
}
