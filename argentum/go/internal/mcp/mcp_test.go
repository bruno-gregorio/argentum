package mcp

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
)

func TestBindMCPPortBusyFallbackAndLimit(t *testing.T) {
	// Occupy 2 consecutive ports and verify BindMCPPort skips to the 3rd.
	ln0, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	basePort := ln0.Addr().(*net.TCPAddr).Port
	ln1, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", basePort+1))
	if err != nil {
		_ = ln0.Close()
		t.Skipf("could not bind adjacent test port %d: %v", basePort+1, err)
	}
	defer func() {
		_ = ln0.Close()
		_ = ln1.Close()
	}()

	// Exhausted limit of 2 must fail cleanly.
	if lnFail, portFail, err := BindMCPPort(basePort, 2); err == nil {
		_ = lnFail.Close()
		t.Fatalf("expected BindMCPPort with maxPorts=2 to fail, got port %d", portFail)
	}

	// Limit of 9 (default) finds basePort+2.
	lnOK, gotPort, err := BindMCPPort(basePort, DefaultMCPMaxPorts)
	if err != nil {
		t.Fatalf("BindMCPPort failed: %v", err)
	}
	_ = lnOK.Close()
	if gotPort != basePort+2 {
		t.Fatalf("gotPort = %d, want %d", gotPort, basePort+2)
	}
}

func TestDiscoveryFileRoundTrip(t *testing.T) {
	dir := t.TempDir()
	want := DiscoveryInfo{
		PID:       1234,
		Port:      10788,
		MCPURL:    "http://127.0.0.1:10788/mcp",
		BaseURL:   "http://127.0.0.1:10788",
		StartedAt: time.Now().UTC().Truncate(time.Second),
	}
	if err := WriteDiscoveryFile(dir, want); err != nil {
		t.Fatalf("WriteDiscoveryFile: %v", err)
	}
	got, err := ReadDiscoveryFile(dir)
	if err != nil {
		t.Fatalf("ReadDiscoveryFile: %v", err)
	}
	if got.Port != want.Port || got.MCPURL != want.MCPURL {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	RemoveDiscoveryFile(dir)
	if _, err := ReadDiscoveryFile(dir); err == nil {
		t.Fatal("expected error after RemoveDiscoveryFile")
	}
}

func TestServerHTTPAndStdioProxyAllToolsExposed(t *testing.T) {
	srv := NewServer(ServerConfig{})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := NewHTTPClient(ts.URL+"/mcp", "agent-a", "task-1")
	if err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	defer func() { _ = c.Close() }()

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
			t.Fatalf("expected tool %q to be available without capability flags", want)
		}
	}
	if _, err := c.CallTool(ctx, "argentum_stealth_status", nil); err != nil {
		t.Fatalf("expected stealth tool to be callable without flags: %v", err)
	}

	// Subscribe + verify RunStdioProxy bridges JSON-RPC over pipes to HTTP server.
	prIn, pwIn := io.Pipe()
	prOut, pwOut := io.Pipe()
	proxyCtx, proxyCancel := context.WithCancel(ctx)
	defer proxyCancel()
	go func() {
		_ = RunStdioProxy(proxyCtx, prIn, pwOut, ts.URL+"/mcp", "agent-stdio", "task-2", nil)
	}()

	_, _ = pwIn.Write([]byte(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{}}` + "\n"))
	buf := make([]byte, 4096)
	n, err := prOut.Read(buf)
	if err != nil {
		t.Fatalf("read stdio proxy response: %v", err)
	}
	if !strings.Contains(string(buf[:n]), `"argentum-mcp"`) {
		t.Fatalf("unexpected stdio proxy initialize response: %s", string(buf[:n]))
	}
	_ = pwIn.Close()
	_ = prOut.Close()
}

func TestServerStartsWhenBrowserIsUnresponsive(t *testing.T) {
	// A browser stuck during startup keeps its CDP pipe open but never answers.
	fromBrowserR, fromBrowserW := io.Pipe()
	toBrowserR, toBrowserW := io.Pipe()
	defer func() { _ = fromBrowserW.Close() }()
	go func() { _, _ = io.Copy(io.Discard, toBrowserR) }()
	browser := cdp.NewBrowserFromPipe(fromBrowserR, toBrowserW, nil, "")
	defer func() { _ = browser.Close() }()

	ready := make(chan *Server, 1)
	go func() { ready <- NewServer(ServerConfig{Browser: browser, DownloadDir: t.TempDir()}) }()

	select {
	case srv := <-ready:
		defer srv.Close()
		ts := httptest.NewServer(srv.Handler())
		defer ts.Close()
		resp, err := http.Get(ts.URL + "/healthz")
		if err != nil {
			t.Fatalf("GET /healthz: %v", err)
		}
		_ = resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			t.Fatalf("unexpected /healthz status %d", resp.StatusCode)
		}
	case <-time.After(startupBrowserCallTimeout + 3*time.Second):
		t.Fatal("NewServer blocked on an unresponsive browser")
	}
}

func TestScreenshotResolutionValidation(t *testing.T) {
	srv := NewServer(ServerConfig{})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c := NewHTTPClient(ts.URL+"/mcp", "agent-shot", "task-1")
	if err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}
	defer func() { _ = c.Close() }()

	if _, err := c.CallTool(ctx, "tab_create", map[string]any{"url": "about:blank"}); err != nil {
		t.Fatalf("tab_create: %v", err)
	}
	if _, err := c.CallTool(ctx, "screenshot", map[string]any{"resolution": "bogus-res"}); err == nil {
		t.Fatal("expected unsupported resolution preset to fail")
	}
}

func TestDOMMirrorLifecycleAndCleanup(t *testing.T) {
	mirrorDir := t.TempDir()
	srv := NewServer(ServerConfig{DOMMirrorDir: mirrorDir})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	c := NewHTTPClient(ts.URL+"/mcp", "agent-dom", "task-1")
	if err := c.Initialize(ctx); err != nil {
		t.Fatalf("Initialize: %v", err)
	}

	res, err := c.CallTool(ctx, "tab_create", map[string]any{"url": "about:blank"})
	if err != nil {
		t.Fatalf("tab_create: %v", err)
	}
	_ = res

	syncRes, err := c.CallTool(ctx, "dom_mirror", nil)
	if err != nil {
		t.Fatalf("dom_mirror sync: %v", err)
	}
	path, _ := syncRes.StructuredContent.(map[string]any)["path"].(string)
	uri, _ := syncRes.StructuredContent.(map[string]any)["uri"].(string)
	if path == "" || uri == "" {
		t.Fatalf("expected path and uri from dom_mirror, got %+v", syncRes.StructuredContent)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", path, err)
	}
	if st.Mode().Perm()&0o222 != 0 {
		t.Fatalf("expected read-only mirror file, got mode %o", st.Mode().Perm())
	}

	contents, err := c.ReadResource(ctx, uri)
	if err != nil || len(contents) == 0 || !strings.Contains(contents[0].Text, "READ-ONLY Argentum DOM mirror") {
		t.Fatalf("unexpected ReadResource(%s): %+v (err=%v)", uri, contents, err)
	}

	// Explicit clear removes the file.
	if _, err := c.CallTool(ctx, "dom_mirror", map[string]any{"action": "clear"}); err != nil {
		t.Fatalf("dom_mirror clear: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected mirror file removed on clear, stat err=%v", err)
	}

	// Re-sync then close client session -> disconnect cleanup must remove it automatically.
	if _, err := c.CallTool(ctx, "dom_mirror", nil); err != nil {
		t.Fatalf("dom_mirror re-sync: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("expected mirror file recreated: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("client Close: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected mirror file removed on agent disconnect, stat err=%v", err)
	}
}

func TestProbeMCPPort(t *testing.T) {
	ctx := context.Background()

	// 1) Free port -> PortFree.
	lnFree, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	freePort := lnFree.Addr().(*net.TCPAddr).Port
	_ = lnFree.Close()
	if st := ProbeMCPPort(ctx, freePort); st != PortFree {
		t.Fatalf("free port status = %v, want PortFree", st)
	}

	// 2) Live Argentum MCP server -> PortLiveArgentum.
	srv := NewServer(ServerConfig{Port: 0})
	defer srv.Close()
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()
	argPort := ts.Listener.Addr().(*net.TCPAddr).Port
	if st := ProbeMCPPort(ctx, argPort); st != PortLiveArgentum {
		t.Fatalf("live Argentum status = %v, want PortLiveArgentum", st)
	}

	// 3) Non-Argentum HTTP server -> PortOccupiedOther.
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true,"server":"other"}`))
	}))
	defer other.Close()
	otherPort := other.Listener.Addr().(*net.TCPAddr).Port
	if st := ProbeMCPPort(ctx, otherPort); st != PortOccupiedOther {
		t.Fatalf("non-Argentum server status = %v, want PortOccupiedOther", st)
	}
}
