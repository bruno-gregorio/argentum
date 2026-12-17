package e2e

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

type projectFixture struct {
	t       *testing.T
	dir     string
	dataDir string
}

func newProject(t *testing.T, name, settings string) *projectFixture {
	t.Helper()
	p := &projectFixture{
		t: t, dir: t.TempDir(),
		dataDir: filepath.Join(filepath.Dir(userConfigRoot), "argentum-projects", name),
	}
	if err := os.WriteFile(filepath.Join(p.dir, "argentum.yaml"), []byte("name: "+name+"\nheadless: true\n"+settings), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(p.stop)
	return p
}

var userConfigRoot string

// stdio starts one MCP client the way an agent does, from the project's folder with no settings.
func (p *projectFixture) stdio(ctx context.Context, args ...string) (string, error) {
	args = append([]string{"--mcp-stdio", "--argentum-chrome-bin=" + resolveBrowserBinary(p.t), "--no-sandbox", "--no-first-run"}, args...)
	cmd := exec.CommandContext(ctx, resolveArgentumLauncherBinary(p.t), args...)
	cmd.Dir = p.dir
	var stderr safeBuffer
	cmd.Stderr = &stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return "", err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		return "", err
	}
	_, _ = io.WriteString(in, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}}`+"\n")
	line, _ := bufio.NewReader(out).ReadString('\n')
	_ = in.Close()
	_ = cmd.Wait()
	if !strings.Contains(line, `"result"`) {
		return "", fmt.Errorf("initialize = %q, stderr: %s", line, stderr.String())
	}
	return line, nil
}

func (p *projectFixture) start(ctx context.Context) *mcpBrowserInstance {
	p.t.Helper()
	if _, err := p.stdio(ctx); err != nil {
		p.t.Fatal(err)
	}
	info, ok := mcp.LiveInstance(ctx, p.dataDir)
	if !ok {
		p.t.Fatalf("no running instance in %s", p.dataDir)
	}
	return &mcpBrowserInstance{Discovery: info, UserDataDir: p.dataDir}
}

func (p *projectFixture) stop() {
	info, err := mcp.ReadDiscoveryFile(p.dataDir)
	if err != nil {
		return
	}
	if proc, err := os.FindProcess(info.PID); err == nil {
		_ = proc.Signal(os.Interrupt)
	}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if _, err := os.Stat(mcp.DiscoveryPath(p.dataDir)); err != nil {
			return
		}
	}
	p.t.Errorf("project in %s did not stop", p.dataDir)
}

func (p *projectFixture) open(ctx context.Context, inst *mcpBrowserInstance, url string) *promptsFixture {
	p.t.Helper()
	f := &promptsFixture{t: p.t, ctx: ctx, c: newInitializedMCPClient(p.t, ctx, inst, "", "")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(p.t, ctx, f.c, "tab_create", map[string]any{"url": url}, &tab)
	f.tabID = tab.ID
	mustCallToolJSON(p.t, ctx, f.c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#page"}, nil)
	return f
}

func TestProjectConfig(t *testing.T) {
	userConfigRoot = isolateUserConfigDir(t)
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		_, _ = w.Write([]byte(`<!doctype html><body id="page">`))
	}))
	defer site.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	a := newProject(t, "project-a", "screen: {width: 1366, height: 768, scale: 2}\n")
	b := newProject(t, "project-b", "spoof: {os: windows, locale: pt-BR, timezone: America/Sao_Paulo, overrides: {navigator: {hardwareConcurrency: 6}}}\nscreen: {width: 1600, height: 900}\n")

	// Several agents may start in the same project at once; they share one browser.
	errs := make(chan error, 4)
	for range cap(errs) {
		go func() { _, err := a.stdio(ctx); errs <- err }()
	}
	for range cap(errs) {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
	instA, instB := a.start(ctx), b.start(ctx)
	if instA.Discovery.PID == instB.Discovery.PID || instA.Discovery.Port == instB.Discovery.Port {
		t.Fatalf("projects share an instance: %+v, %+v", instA.Discovery, instB.Discovery)
	}

	// Each project has its own logins.
	pageA, pageB := a.open(ctx, instA, site.URL), b.open(ctx, instB, site.URL)
	pageA.eval(`document.cookie = "login=a; max-age=86400"; localStorage.login = "a"; 0`)
	pageB.waitEval(`document.cookie + "|" + localStorage.login`, "|undefined")
	pageB.eval(`document.cookie = "login=b; max-age=86400"; 0`)
	pageA.waitEval(`document.cookie + "|" + localStorage.login`, "login=a|a")

	// The file sets the simulated screen and computer.
	pageA.waitEval(`[screen.width, screen.height, devicePixelRatio].join()`, "1366,768,2")
	pageB.waitEval(`[screen.width, screen.height, devicePixelRatio, navigator.platform, navigator.language, navigator.hardwareConcurrency, Intl.DateTimeFormat().resolvedOptions().timeZone].join()`,
		"1600,900,1,Win32,pt-BR,6,America/Sao_Paulo")

	// A global MCP command with its own settings still uses the project's browser, cold or running.
	global := t.TempDir()
	c := newProject(t, "project-c", "")
	for range 2 {
		if _, err := c.stdio(ctx, "--headless", "--user-data-dir="+global); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok := mcp.LiveInstance(ctx, c.dataDir); !ok {
		t.Fatal("the global --user-data-dir replaced the project's")
	}
	if files, _ := os.ReadDir(global); len(files) != 0 {
		t.Errorf("the global folder was used: %v", files)
	}

	// A headless browser cannot become a window, so asking for one is an error, not silence.
	if _, err := a.stdio(ctx, "--headed"); err == nil || !strings.Contains(err.Error(), "already running without a window") {
		t.Fatalf("--headed on a headless instance: %v", err)
	}

	// The same name with other settings is an error, which must not disturb the running browser.
	other := newProject(t, "project-a", "screen: {width: 800, height: 600}\n")
	if _, err := other.stdio(ctx); err == nil || !strings.Contains(err.Error(), "already running with different settings") {
		t.Fatalf("same name, other settings: %v", err)
	}

	// With the same settings, projects share one browser and its logins.
	sibling := newProject(t, "project-a", "screen: {width: 1366, height: 768, scale: 2}\n")
	instS := sibling.start(ctx)
	if instS.Discovery.PID != instA.Discovery.PID {
		t.Fatalf("same name, different instances: %+v, %+v", instS.Discovery, instA.Discovery)
	}
	sibling.open(ctx, instS, site.URL).waitEval(`document.cookie`, "login=a")

	// Logins survive a restart. Cookies reach the disk when the browser closes.
	a.stop()
	pageA = sibling.open(ctx, sibling.start(ctx), site.URL)
	pageA.waitEval(`document.cookie + "|" + localStorage.login`, "login=a|a")
}
