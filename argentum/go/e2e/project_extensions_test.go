package e2e

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
)

// TestMain keeps the user's own extensions file out of the tests.
func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "argentum-config-*")
	if err != nil {
		panic(err)
	}
	for _, env := range []string{"XDG_CONFIG_HOME", "AppData"} {
		_ = os.Setenv(env, tmp)
	}
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

func TestProjectExtensions(t *testing.T) {
	userConfigRoot = isolateUserConfigDir(t)
	url := servePage(t, `<!doctype html><body id="page"><button id="b">b</button>`)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	// Each extension adds its name to the page's class list.
	makeExtension := func(name string) string {
		dir := filepath.Join(t.TempDir(), name)
		for file, content := range map[string]string{
			"manifest.json": `{"manifest_version":3,"name":"` + name + `","version":"1","content_scripts":[{"matches":["<all_urls>"],"js":["c.js"],"run_at":"document_start"}]}`,
			"c.js":          `document.documentElement.classList.add("` + name + `")`,
		} {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, file), []byte(content), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		return filepath.ToSlash(dir)
	}
	projects := filepath.Join(filepath.Dir(userConfigRoot), "argentum-projects")
	if err := os.MkdirAll(projects, 0o755); err != nil {
		t.Fatal(err)
	}
	global := fmt.Sprintf("blocker: {path: %q}\nhelper: {path: %q, enabled: false}\n", makeExtension("blocker"), makeExtension("helper"))
	if err := os.WriteFile(filepath.Join(projects, "extensions.yaml"), []byte(global), 0o600); err != nil {
		t.Fatal(err)
	}
	const loaded = `[...document.documentElement.classList].sort().join()`

	for name, c := range map[string]struct{ settings, want string }{
		"ext-global":   {"", "blocker"},
		"ext-override": {"extensions: {blocker: false, helper: true}\n", "helper"},
		"ext-none":     {"extensions: {blocker: false}\n", ""},
	} {
		p := newProject(t, name, c.settings)
		p.open(ctx, p.start(ctx), url).waitEval(loaded, c.want)
	}

	// An extension installed by hand stays, whatever the project says about the listed ones.
	own := newProject(t, "ext-own", "extensions: {blocker: false}\n")
	browser, err := cdp.LaunchPipe(ctx, cdp.LaunchOptions{
		BinaryPath: resolveBrowserBinary(t), Headless: true,
		ExtraArgs: []string{"--user-data-dir=" + own.dataDir, "--enable-unsafe-extension-debugging"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = browser.Send(ctx, "", "Extensions.loadUnpacked", map[string]any{"path": makeExtension("own")})
	_ = browser.Close()
	if err != nil {
		t.Fatal(err)
	}
	// Chromium forgets extensions installed this way, unlike those that a person installs.
	prefs := filepath.Join(own.dataDir, "Default", "Preferences")
	data, err := os.ReadFile(prefs)
	if err != nil {
		t.Fatal(err)
	}
	const installedViaCDP = 1 << 15
	cleared := false
	kept := regexp.MustCompile(`"creation_flags":\d+`).ReplaceAllStringFunc(string(data), func(m string) string {
		flags, _ := strconv.Atoi(strings.TrimPrefix(m, `"creation_flags":`))
		cleared = cleared || flags&installedViaCDP != 0
		return fmt.Sprintf(`"creation_flags":%d`, flags&^installedViaCDP)
	})
	if !cleared {
		t.Fatal("the extension is not in the profile")
	}
	if err := os.WriteFile(prefs, []byte(kept), 0o600); err != nil {
		t.Fatal(err)
	}
	page := own.open(ctx, own.start(ctx), url)
	page.call("navigate", map[string]any{"url": "chrome://extensions/"})
	page.eval(`chrome.developerPrivate.updateProfileConfiguration({inDeveloperMode: true}).then(() => 0)`)
	page.call("navigate", map[string]any{"url": url})
	page.waitEval(loaded, "own")

	// The global list also applies without a project, next to --load-extension.
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--load-extension=" + makeExtension("typed")}})
	openTab(t, ctx, inst, "", url).waitEval(loaded, "blocker,typed")

	// The running browser of a project cannot change its extensions.
	other := newProject(t, "ext-global", "extensions: {helper: true}\n")
	if _, err := other.stdio(ctx); err == nil || !strings.Contains(err.Error(), "already running with different settings") {
		t.Errorf("other extensions: %v", err)
	}
}
