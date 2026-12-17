package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

func TestMCP_BrowserSpawnsSidecarAndCustomPort(t *testing.T) {
	port := allocateFreePort(t)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    port,
		WaitForMCP: true,
		Headless:   true,
	})
	if inst.Discovery.Port != port {
		t.Fatalf("Discovery.Port = %d, want %d", inst.Discovery.Port, port)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	// Client 1: Streamable HTTP.
	cHTTP := newInitializedMCPClient(t, ctx, inst, "agent-http", "task-1")
	tools, err := cHTTP.ListTools(ctx)
	if err != nil || len(tools) < 15 {
		t.Fatalf("ListTools: len=%d err=%v", len(tools), err)
	}

	// Client 2: --mcp-stdio proxy connecting to the running browser sidecar.
	proxyCmd := exec.Command(inst.LauncherBin,
		"--mcp-stdio",
		"--user-data-dir="+inst.UserDataDir,
		"--mcp-agent-id=agent-stdio",
		"--mcp-session-key=task-2",
	)
	cStdio, err := mcp.NewStdioClient(proxyCmd)
	if err != nil {
		t.Fatalf("NewStdioClient: %v", err)
	}
	defer func() { _ = cStdio.Close() }()
	if err := cStdio.Initialize(ctx); err != nil {
		t.Fatalf("Stdio Initialize: %v", err)
	}
	var sessOut struct {
		Sessions []any `json:"sessions"`
	}
	mustCallToolJSON(t, ctx, cStdio, "session_create", map[string]any{"agent_id": "agent-stdio"}, nil)
	mustCallToolJSON(t, ctx, cStdio, "session_list", nil, &sessOut)
	if len(sessOut.Sessions) == 0 {
		t.Fatal("expected active stdio session")
	}
}

func TestMCP_WindowReuseAndNewInstanceAndStdioAutoStart(t *testing.T) {
	port := allocateFreePort(t)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    port,
		WaitForMCP: true,
		Headless:   true,
	})

	// 1) Second launch on the same MCP port without --new-instance exits cleanly (status 0)
	//    without opening a new browser/sidecar or bumping the port.
	secondUserData := t.TempDir()
	secondCmd := exec.Command(inst.LauncherBin,
		"--argentum-chrome-bin="+resolveBrowserBinary(t),
		"--user-data-dir="+secondUserData,
		fmt.Sprintf("--mcp-port=%d", port),
		"--no-sandbox",
		"--headless=new",
		"about:blank",
	)
	if out, err := secondCmd.CombinedOutput(); err != nil {
		t.Fatalf("expected second launch on live Argentum port %d to exit 0, got err=%v\n%s", port, err, string(out))
	}
	if _, err := mcp.ReadDiscoveryFile(secondUserData); err == nil {
		t.Fatal("expected no discovery file for reused-instance launch")
	}

	// 1b) Its URLs open in the running instance.
	opened := make(chan struct{}, 1)
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/from-second-launch" {
			select {
			case opened <- struct{}{}:
			default:
			}
		}
	}))
	defer srv.Close()
	urlCmd := exec.Command(inst.LauncherBin, "--argentum-chrome-bin="+resolveBrowserBinary(t),
		fmt.Sprintf("--mcp-port=%d", port), srv.URL+"/from-second-launch")
	if out, err := urlCmd.CombinedOutput(); err != nil {
		t.Fatalf("second launch with a URL: %v\n%s", err, out)
	}
	select {
	case <-opened:
	case <-time.After(10 * time.Second):
		t.Fatal("the running instance did not open the second launch's URL")
	}

	// 2) Default launch on a port held by a non-Argentum listener fails without bumping.
	lnNonArg, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	busyPort := lnNonArg.Addr().(*net.TCPAddr).Port
	defer func() { _ = lnNonArg.Close() }()
	failCmd := exec.Command(inst.LauncherBin,
		"--argentum-chrome-bin="+resolveBrowserBinary(t),
		"--user-data-dir="+t.TempDir(),
		fmt.Sprintf("--mcp-port=%d", busyPort),
		"--no-sandbox",
		"--headless=new",
	)
	if err := failCmd.Run(); err == nil {
		t.Fatalf("expected launch without --new-instance on non-Argentum port %d to fail", busyPort)
	}

	// 3) With --new-instance, busy P and P+1 bump to P+2 and start a separate instance.
	ln0, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	basePort := ln0.Addr().(*net.TCPAddr).Port
	ln1, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", basePort+1))
	if err != nil {
		_ = ln0.Close()
		t.Skipf("adjacent port %d busy: %v", basePort+1, err)
	}
	defer func() {
		_ = ln0.Close()
		_ = ln1.Close()
	}()

	instBump := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    basePort,
		ExtraArgs:  []string{"--new-instance"},
		WaitForMCP: true,
		Headless:   true,
	})
	if instBump.Discovery.Port != basePort+2 {
		t.Fatalf("expected --new-instance fallback port %d, got %d", basePort+2, instBump.Discovery.Port)
	}

	// 4) Exhausted --mcp-max-ports with --new-instance keeps browser running cleanly.
	ln2, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", basePort+2))
	if err == nil {
		defer func() { _ = ln2.Close() }()
		instFail := launchArgentumWithMCP(t, mcpLaunchConfig{
			MCPPort:     basePort,
			MCPMaxPorts: 3,
			ExtraArgs:   []string{"--new-instance"},
			WaitForMCP:  false,
			Headless:    true,
		})
		time.Sleep(1200 * time.Millisecond)
		if _, err := mcp.ReadDiscoveryFile(instFail.UserDataDir); err == nil {
			t.Fatal("expected no discovery file when all candidate MCP ports are busy")
		}
		if instFail.Cmd.ProcessState != nil && instFail.Cmd.ProcessState.Exited() {
			t.Fatalf("browser should remain running when MCP port binding fails")
		}
	}

	// 5) --mcp-stdio against a free port auto-starts an Argentum instance and serves MCP over stdio.
	stdioPort := allocateFreePort(t)
	stdioDir := t.TempDir()
	t.Cleanup(func() {
		if info, err := mcp.ReadDiscoveryFile(stdioDir); err == nil {
			if info.BrowserPID > 0 {
				if p, err := os.FindProcess(info.BrowserPID); err == nil {
					_ = p.Kill()
				}
			}
			if info.PID > 0 {
				if p, err := os.FindProcess(info.PID); err == nil {
					_ = p.Kill()
				}
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	stdioCmd := exec.Command(inst.LauncherBin,
		"--mcp-stdio",
		"--argentum-chrome-bin="+resolveBrowserBinary(t),
		"--user-data-dir="+stdioDir,
		fmt.Sprintf("--mcp-port=%d", stdioPort),
		"--mcp-agent-id=agent-autostart",
		"--no-sandbox",
		"--headless=new",
	)
	cAuto, err := mcp.NewStdioClient(stdioCmd)
	if err != nil {
		t.Fatalf("NewStdioClient auto-start: %v", err)
	}
	defer func() { _ = cAuto.Close() }()
	if err := cAuto.Initialize(ctx); err != nil {
		t.Fatalf("Initialize auto-started stdio: %v", err)
	}
	tools, err := cAuto.ListTools(ctx)
	if err != nil || len(tools) < 15 {
		t.Fatalf("ListTools via auto-started stdio: len=%d err=%v", len(tools), err)
	}
}

// Headless Chromium opens an Incognito window when --user-data-dir is absent, so
// a regular-profile tab must not be inserted into it.
func TestMCP_HeadlessDefaultProfileCreatesTabs(t *testing.T) {
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:            0,
		WaitForMCP:         true,
		Headless:           true,
		DefaultUserDataDir: true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	for _, agent := range []string{"agent-default", "agent-isolated"} {
		c := newInitializedMCPClient(t, ctx, inst, agent, "t1")
		var tab struct {
			TabID string `json:"tab_id"`
		}
		res := mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": "about:blank"}, &tab)
		if res.IsError || tab.TabID == "" {
			t.Fatalf("%s: tab_create failed: %+v", agent, res)
		}
	}
}

// Without a display server the launcher must fall back to headless instead of
// letting Chromium fail, keep the regular profile, and use a desktop-size screen.
func TestMCP_NoDisplayStartsHeadless(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("display detection is Linux-only")
	}
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:            0,
		WaitForMCP:         true,
		DefaultUserDataDir: true,
		Env:                []string{"DISPLAY=", "WAYLAND_DISPLAY="},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-no-display", "t1")
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": "about:blank"}, nil)
	var screen struct {
		Value string `json:"value"`
	}
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{"expression": "screen.width + 'x' + screen.height"}, &screen)
	if screen.Value != "1920x1080" {
		t.Fatalf("headless screen = %q, want 1920x1080", screen.Value)
	}
	if _, err := os.Stat(filepath.Join(inst.UserDataDir, "Default")); err != nil {
		t.Fatalf("regular profile not used: %v", err)
	}
}

func TestMCP_DisableMCPFlag(t *testing.T) {
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		DisableMCP: true,
		WaitForMCP: false,
		Headless:   true,
	})
	time.Sleep(1 * time.Second)
	if _, err := mcp.ReadDiscoveryFile(inst.UserDataDir); err == nil {
		t.Fatal("expected no discovery file when --disable-mcp is passed")
	}
}

func TestMCP_AllToolsAvailableWithoutCapabilityFlags(t *testing.T) {
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-cap", "t1")
	tools, err := c.ListTools(ctx)
	if err != nil {
		t.Fatalf("ListTools: %v", err)
	}
	seen := make(map[string]bool, len(tools))
	for _, tl := range tools {
		seen[tl.Name] = true
	}
	for _, want := range []string{"stream_video_start", "network_requests", "input_sequence", "cookies_get", "console_messages", "argentum_stealth_status"} {
		if !seen[want] {
			t.Fatalf("expected tool %q to be listed without --mcp-caps", want)
		}
	}
	if _, err := c.CallTool(ctx, "argentum_stealth_status", nil); err != nil {
		t.Fatalf("expected stealth tool to succeed without --mcp-caps: %v", err)
	}
}

func TestMCP_NoOpenDebugPort(t *testing.T) {
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		WaitForMCP: true,
		Headless:   true,
	})
	cmdline, err := readProcessCmdline(inst.Discovery.BrowserPID)
	if err != nil {
		t.Skipf("cannot read browser cmdline for pid %d: %v", inst.Discovery.BrowserPID, err)
	}
	if strings.Contains(cmdline, "--remote-debugging-port") {
		t.Fatalf("browser cmdline must not contain --remote-debugging-port: %s", cmdline)
	}
	if strings.Contains(cmdline, "--remote-debugging-pipe") {
		t.Fatalf("browser cmdline must not contain --remote-debugging-pipe (uses ARGENTUM_CDP_PIPE): %s", cmdline)
	}
	if strings.Contains(cmdline, "--remote-debugging-io-pipes") {
		t.Fatalf("browser cmdline must not contain --remote-debugging-io-pipes (uses ARGENTUM_CDP_PIPE_HANDLES): %s", cmdline)
	}

	// Verify /healthz works on MCP port without DevTools TCP socket.
	resp, err := http.Get(inst.Discovery.BaseURL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz = %d", resp.StatusCode)
	}
}
