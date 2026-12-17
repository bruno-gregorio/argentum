package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

var (
	buildArgentumOnce sync.Once
	builtArgentumPath string
	buildArgentumErr  error
)

func resolveArgentumLauncherBinary(t *testing.T) string {
	t.Helper()
	buildArgentumOnce.Do(func() {
		goDir := filepath.Join(getRepoRoot(t), "argentum", "go")
		tmpDir, err := os.MkdirTemp("", "argentum-e2e-bin-*")
		if err != nil {
			buildArgentumErr = err
			return
		}
		binName := "argentum"
		if runtime.GOOS == "windows" {
			binName = "argentum.exe"
		}
		outBin := filepath.Join(tmpDir, binName)
		cmd := exec.Command("go", "build", "-o", outBin, "./cmd/argentum")
		cmd.Dir = goDir
		if out, err := cmd.CombinedOutput(); err != nil {
			buildArgentumErr = fmt.Errorf("go build ./cmd/argentum: %w\n%s", err, string(out))
			return
		}
		builtArgentumPath = outBin
	})
	if buildArgentumErr != nil {
		t.Fatalf("build argentum launcher: %v", buildArgentumErr)
	}
	return builtArgentumPath
}

type mcpBrowserInstance struct {
	Cmd         *exec.Cmd
	UserDataDir string
	Discovery   mcp.DiscoveryInfo
	Stderr      *bytes.Buffer
	LauncherBin string
}

type mcpLaunchConfig struct {
	MCPPort     int
	MCPMaxPorts int
	DisableMCP  bool
	ExtraArgs   []string
	Env         []string
	WaitForMCP  bool
	Headless    bool
	// DefaultUserDataDir omits --user-data-dir and redirects the per-user config
	// dir to a temp dir, matching a plain `argentum` launch.
	DefaultUserDataDir bool
}

func launchArgentumWithMCP(t *testing.T, cfg mcpLaunchConfig) *mcpBrowserInstance {
	t.Helper()
	chromeBin := resolveBrowserBinary(t)
	launcherBin := resolveArgentumLauncherBinary(t)
	userDataDir := t.TempDir()

	args := []string{"--argentum-chrome-bin=" + chromeBin}
	if cfg.DefaultUserDataDir {
		userDataDir = isolateUserConfigDir(t)
	} else {
		args = append(args, "--user-data-dir="+userDataDir)
	}
	args = append(args,
		"--no-sandbox",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
	)
	if cfg.Headless {
		args = append(args, "--headless=new")
	}
	if cfg.DisableMCP {
		args = append(args, "--disable-mcp")
	} else {
		args = append(args, fmt.Sprintf("--mcp-port=%d", cfg.MCPPort))
		if cfg.MCPMaxPorts > 0 {
			args = append(args, fmt.Sprintf("--mcp-max-ports=%d", cfg.MCPMaxPorts))
		}
	}
	args = append(args, cfg.ExtraArgs...)
	args = append(args, "about:blank")

	var stderrBuf safeBuffer
	cmd := exec.Command(launcherBin, args...)
	cmd.Stderr = &stderrBuf
	cmd.Stdout = &stderrBuf
	if len(cfg.Env) > 0 {
		cmd.Env = append(os.Environ(), cfg.Env...)
	}

	if err := cmd.Start(); err != nil {
		t.Fatalf("start argentum: %v", err)
	}

	inst := &mcpBrowserInstance{
		Cmd:         cmd,
		UserDataDir: userDataDir,
		Stderr:      &stderrBuf.buf,
		LauncherBin: launcherBin,
	}

	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("=== Argentum MCP failure diagnostics ===\nuser-data-dir: %s\ndiscovery: %+v\nstderr:\n%s",
				userDataDir, inst.Discovery, stderrBuf.String())
		}
		if cmd.Process != nil {
			_ = cmd.Process.Signal(os.Interrupt)
			done := make(chan error, 1)
			go func() { done <- cmd.Wait() }()
			select {
			case <-done:
			case <-time.After(4 * time.Second):
				_ = cmd.Process.Kill()
				<-done
			}
		}
	})

	if cfg.WaitForMCP && !cfg.DisableMCP {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			if info, err := mcp.ReadDiscoveryFile(userDataDir); err == nil && info.MCPURL != "" {
				inst.Discovery = info
				return inst
			}
			time.Sleep(50 * time.Millisecond)
		}
		t.Fatalf("timed out waiting for %s/argentum-mcp.json; stderr:\n%s", userDataDir, stderrBuf.String())
	}
	return inst
}

// isolateUserConfigDir points the per-user config dir at a temp dir and returns
// the discovery dir the launcher uses when --user-data-dir is absent.
func isolateUserConfigDir(t *testing.T) string {
	t.Helper()
	tmp := t.TempDir()
	switch runtime.GOOS {
	case "windows":
		t.Setenv("AppData", tmp)
	case "darwin":
		t.Setenv("HOME", tmp)
	default:
		t.Setenv("XDG_CONFIG_HOME", tmp)
	}
	cfgDir, err := os.UserConfigDir()
	if err != nil {
		t.Fatalf("resolve user config dir: %v", err)
	}
	return filepath.Join(cfgDir, "argentum")
}

type safeBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *safeBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}

func (s *safeBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

func allocateFreePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("allocate free port: %v", err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func newInitializedMCPClient(t *testing.T, ctx context.Context, inst *mcpBrowserInstance, agentID, sessionKey string) *mcp.Client {
	t.Helper()
	c := mcp.NewHTTPClient(inst.Discovery.MCPURL, agentID, sessionKey)
	if err := c.Initialize(ctx); err != nil {
		t.Fatalf("MCP Initialize(%s/%s): %v", agentID, sessionKey, err)
	}
	t.Cleanup(func() { _ = c.Close() })
	return c
}

func mustCallToolJSON(t *testing.T, ctx context.Context, c *mcp.Client, name string, args map[string]any, dst any) mcp.ToolCallResult {
	t.Helper()
	res, err := c.CallTool(ctx, name, args)
	if err != nil {
		t.Fatalf("CallTool(%s): %v", name, err)
	}
	if dst != nil && len(res.Content) > 0 && res.Content[0].Text != "" {
		if err := json.Unmarshal([]byte(res.Content[0].Text), dst); err != nil {
			t.Fatalf("unmarshal %s result (%s): %v", name, res.Content[0].Text, err)
		}
	}
	return res
}
