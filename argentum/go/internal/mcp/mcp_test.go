package mcp

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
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

func TestServerHTTPAndStdioProxyAndCapGating(t *testing.T) {
	// Default core-only server.
	coreSrv := NewServer(ServerConfig{Capabilities: []string{"core"}})
	defer coreSrv.Close()
	ts := httptest.NewServer(coreSrv.Handler())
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
	for _, tl := range tools {
		if tl.Name == "stream_video_start" || tl.Name == "network_requests" {
			t.Fatalf("tool %q should be gated out when only core caps enabled", tl.Name)
		}
	}
	if _, err := c.CallTool(ctx, "stream_video_start", nil); err == nil {
		t.Fatal("expected calling disabled capability tool to error")
	}

	// Subscribe + verify RunStdioProxy bridges JSON-RPC over pipes to HTTP server.
	prIn, pwIn := io.Pipe()
	prOut, pwOut := io.Pipe()
	proxyCtx, proxyCancel := context.WithCancel(ctx)
	defer proxyCancel()
	go func() {
		_ = RunStdioProxy(proxyCtx, prIn, pwOut, ts.URL+"/mcp", "agent-stdio", "task-2")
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

func TestScreenshotResolutionValidationAndFitScale(t *testing.T) {
	srv := NewServer(ServerConfig{Capabilities: []string{"core"}})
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
	if got := fitScaleFactor(1920, 1080, 1280, 720); got < 0.66 || got > 0.67 {
		t.Fatalf("fitScaleFactor(1920x1080 -> 1280x720) = %v", got)
	}
	if got := fitScaleFactor(800, 600, 1280, 720); got != 1.0 {
		t.Fatalf("fitScaleFactor(smaller than bounds) = %v, want 1.0", got)
	}
}
