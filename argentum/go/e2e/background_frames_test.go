package e2e

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

// TestForegroundTabs_BackgroundTabsDrawAtFullRate compares the frame rate of background tabs with the
// one a tab has on its own, and checks that it does not depend on which tab is active. The page changes
// now and then: one that never changes, or changes in every frame, hides a background tab that waits.
func TestForegroundTabs_BackgroundTabsDrawAtFullRate(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()
	browser := launchBinary(t, resolveBrowserBinary(t), nil, false, 25*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	var tabs []*cdp.Page
	open := func() {
		t.Helper()
		p, err := browser.NewPage(ctx, false)
		if err != nil {
			t.Fatalf("NewPage: %v", err)
		}
		if err := p.Navigate(ctx, srv.URL+"/sites/foreground-tabs"); err != nil {
			t.Fatalf("Navigate: %v", err)
		}
		waitForFGProbe(t, ctx, p)
		if _, err := p.Evaluate(ctx, `setInterval(() => { document.getElementById("probe-btn").textContent = Date.now(); }, 100)`); err != nil {
			t.Fatalf("Evaluate: %v", err)
		}
		tabs = append(tabs, p)
	}
	// rates returns the frames per second of every tab over the same period.
	rates := func() []float64 {
		t.Helper()
		const period = 3 * time.Second
		before := make([]int, len(tabs))
		start := make([]time.Time, len(tabs))
		for i, p := range tabs {
			before[i], start[i] = readFGSnapshot(t, ctx, p).RafCount, time.Now()
		}
		time.Sleep(period)
		out := make([]float64, len(tabs))
		for i, p := range tabs {
			out[i] = float64(readFGSnapshot(t, ctx, p).RafCount-before[i]) / time.Since(start[i]).Seconds()
		}
		return out
	}

	open()
	alone := rates()[0]
	t.Logf("one tab: %.0f fps", alone)
	for len(tabs) < 4 {
		open()
	}
	for _, active := range []int{len(tabs) - 1, 0} {
		if err := browser.ActivateTarget(ctx, tabs[active].TargetID()); err != nil {
			t.Fatalf("ActivateTarget(%d): %v", active, err)
		}
		time.Sleep(500 * time.Millisecond)
		got := rates()
		t.Logf("tab %d active: %.0f fps", active, got)
		for i, fps := range got {
			if fps < alone/2 {
				t.Errorf("tab %d active: tab %d draws %.0f fps, want about %.0f", active, i, fps, alone)
			}
		}
	}
}
