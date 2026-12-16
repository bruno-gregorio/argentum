package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
)

// waitForTarget polls until some target's URL or title contains want.
func waitForTarget(t *testing.T, ctx context.Context, browser *cdp.Browser, want string) {
	t.Helper()
	var last string
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); time.Sleep(100 * time.Millisecond) {
		raw, err := browser.Send(ctx, "", "Target.getTargets", nil)
		if err != nil {
			t.Fatalf("Target.getTargets: %v", err)
		}
		var res struct {
			TargetInfos []struct {
				Title string `json:"title"`
				URL   string `json:"url"`
			} `json:"targetInfos"`
		}
		if err := json.Unmarshal(raw, &res); err != nil {
			t.Fatalf("unmarshal targets: %v", err)
		}
		for _, info := range res.TargetInfos {
			if strings.Contains(info.URL, want) || strings.Contains(info.Title, want) {
				return
			}
		}
		last = string(raw)
	}
	t.Fatalf("no target matches %q; targets: %s", want, last)
}

func TestForegroundTabs_HeadlessMatchesWindowed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte("<!doctype html><title>page</title>"))
	}))
	defer srv.Close()

	// chrome.action.openPopup() only works in an active window, so the
	// extension reports the outcome through the page title.
	extDir := t.TempDir()
	for name, content := range map[string]string{
		"manifest.json": `{"manifest_version": 3, "name": "parity", "version": "1",
			"background": {"service_worker": "background.js"},
			"content_scripts": [{"matches": ["http://127.0.0.1/first"], "js": ["content.js"]}],
			"action": {"default_popup": "popup.html"}}`,
		"background.js": `chrome.runtime.onMessage.addListener((msg, sender, reply) => {
			chrome.action.openPopup().then(() => reply("popup-opened"), e => reply(e.message));
			return true;
		});`,
		"content.js": `chrome.runtime.sendMessage("open", result => { document.title = result; });`,
		"popup.html": `popup`,
	} {
		if err := os.WriteFile(filepath.Join(extDir, name), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}

	bin := resolveBrowserBinary(t)
	userDataDir := t.TempDir()
	browser := launchBinaryWithArgs(t, bin, nil, []string{
		"--user-data-dir=" + userDataDir,
		"--load-extension=" + extDir,
		srv.URL + "/first",
		srv.URL + "/second",
	}, false, 25*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	t.Run("multiple_urls", func(t *testing.T) {
		waitForTarget(t, ctx, browser, "/first")
		waitForTarget(t, ctx, browser, "/second")
	})

	t.Run("window_is_active", func(t *testing.T) {
		waitForTarget(t, ctx, browser, "popup-opened")
	})

	t.Run("first_run_is_recorded", func(t *testing.T) {
		if _, err := os.Stat(filepath.Join(userDataDir, "First Run")); err != nil {
			t.Fatalf("first run sentinel missing: %v", err)
		}
	})

	t.Run("second_launch_opens_in_running_browser", func(t *testing.T) {
		cmd := exec.CommandContext(ctx, bin, "--headless=new", "--no-sandbox", "--user-data-dir="+userDataDir, srv.URL+"/third")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("second launch: %v\n%s", err, out)
		}
		waitForTarget(t, ctx, browser, "/third")
	})
}
