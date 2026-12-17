package e2e

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

// deepQuery lists every element of a WebUI page, also those inside shadow roots.
const deepQuery = `const all = (root = document) => [...root.querySelectorAll("*")].flatMap(e => [e, ...(e.shadowRoot ? all(e.shadowRoot) : [])]);`

// discardReasons waits until chrome://discards lists a tab as hidden, and returns why
// Chromium may not discard it.
func discardReasons(t *testing.T, ctx context.Context, browser *cdp.Browser, urlPart string) string {
	t.Helper()
	page, err := browser.NewPage(ctx, false)
	if err != nil {
		t.Fatal(err)
	}
	// Chromium keeps its internal pages off until a button on chrome://chrome-urls is clicked.
	waitTrue := func(what, js string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
			if raw, err := page.Evaluate(ctx, `(() => { `+deepQuery+js+` })()`); err == nil && string(raw) == "true" {
				return
			}
		}
		t.Fatalf("timed out waiting for %s", what)
	}
	if err := page.Navigate(ctx, "chrome://chrome-urls/"); err != nil {
		t.Fatal(err)
	}
	waitTrue("the debug pages button", `const b = all().find(e => e.tagName === "CR-BUTTON"); b?.click(); return !!b;`)
	row := `const row = all().find(e => e.tagName === "TR" && e.innerText.includes("` + urlPart + `"));`
	for deadline := time.Now().Add(10 * time.Second); ; {
		// The setting reaches the browser a moment after the click.
		if err := page.Navigate(ctx, "chrome://discards/"); err != nil {
			t.Fatal(err)
		}
		raw, _ := page.Evaluate(ctx, `location.host`)
		if string(raw) == `"discards"` {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("chrome://discards stayed disabled (at %s)", raw)
		}
		time.Sleep(200 * time.Millisecond)
	}
	if err := page.BringToFront(ctx); err != nil {
		t.Fatal(err)
	}
	waitTrue("the tab to be hidden", row+`return !!row && /\bhidden\b/.test(row.innerText);`)
	raw, err := page.Evaluate(ctx, `(() => { `+deepQuery+row+` return row.querySelector(".tooltip-container").textContent; })()`)
	if err != nil {
		t.Fatal(err)
	}
	var reasons string
	if err := json.Unmarshal(raw, &reasons); err != nil {
		t.Fatal(err)
	}
	return reasons
}

// Chromium must treat background tabs as visible ones when it looks for tabs to discard.
func TestForegroundTabs_BackgroundTabsAreNotDiscarded(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()
	for _, tc := range []struct {
		name      string
		args      []string
		protected bool
	}{
		{"default", nil, true},
		{"disabled by switch", []string{"--disable-all-tabs-foreground"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			browser := launchBinaryWithArgs(t, resolveBrowserBinary(t), nil, tc.args, false, 25*time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
			defer cancel()
			tab, err := browser.NewPage(ctx, false)
			if err != nil {
				t.Fatal(err)
			}
			if err := tab.Navigate(ctx, srv.URL+"/sites/foreground-tabs"); err != nil {
				t.Fatal(err)
			}
			waitForFGProbe(t, ctx, tab)
			reasons := discardReasons(t, ctx, browser, "/sites/foreground-tabs")
			if got := strings.Contains(reasons, "currently visible"); got != tc.protected {
				t.Errorf("protected = %v, want %v (reasons: %s)", got, tc.protected, reasons)
			}
		})
	}
}
