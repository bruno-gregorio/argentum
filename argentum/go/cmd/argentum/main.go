package main

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/control"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

func execFail(bin string, err error) int {
	fmt.Fprintf(os.Stderr, "argentum: exec %s: %v\n", bin, err)
	return 127
}

func main() {
	exePath, err := os.Executable()
	if err != nil {
		exePath = os.Args[0]
	} else if resolved, rerr := filepath.EvalSymlinks(exePath); rerr == nil {
		exePath = resolved
	}

	spec, err := PrepareLaunch(context.Background(), exePath, os.Args[1:], os.Environ(), nil)
	if err != nil {
		fmt.Fprintf(os.Stderr, "argentum: %v\n", err)
		os.Exit(1)
	}

	if spec.PrintConfig {
		if spec.ConfigJSON != "" {
			fmt.Println(spec.ConfigJSON)
		} else {
			fmt.Println("{}")
		}
		return
	}

	if spec.Options.MCPStdio {
		portArg := 0
		if spec.Options.HasMCPPort {
			portArg = spec.Options.MCPPort
		}
		mcpURL, err := mcp.ResolveMCPURL("", portArg, resolveDiscoveryDir(spec.Options))
		if err != nil {
			fmt.Fprintf(os.Stderr, "argentum: resolve MCP URL: %v\n", err)
			os.Exit(1)
		}
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer stop()
		if err := mcp.RunStdioProxy(ctx, os.Stdin, os.Stdout, mcpURL, spec.Options.MCPAgentID, spec.Options.MCPSessionKey); err != nil {
			fmt.Fprintf(os.Stderr, "argentum: mcp stdio proxy: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if spec.Options.DisableMCP {
		os.Exit(execBrowser(spec))
	}

	code := runWithMCPSidecar(spec)
	os.Exit(code)
}

func resolveDiscoveryDir(opts LauncherOptions) string {
	if opts.UserDataDir != "" {
		return opts.UserDataDir
	}
	if cfgDir, err := os.UserConfigDir(); err == nil && cfgDir != "" {
		return filepath.Join(cfgDir, "argentum")
	}
	return os.TempDir()
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, a := range args {
		if a == prefix || strings.HasPrefix(a, prefix+"=") {
			return true
		}
	}
	return false
}

func runWithMCPSidecar(spec LaunchSpec) int {
	opts := spec.Options
	discoveryDir := resolveDiscoveryDir(opts)
	_ = os.MkdirAll(discoveryDir, 0o755)

	chromeArgs := append([]string(nil), spec.Args...)
	hasDebugPort := hasArgPrefix(chromeArgs, "--remote-debugging-port")
	hasDebugPipe := hasArgPrefix(chromeArgs, "--remote-debugging-pipe")

	var (
		toChromeR, toChromeW     *os.File
		fromChromeR, fromChromeW *os.File
		usePipe                  bool
	)
	controlSocket := filepath.Join(discoveryDir, "argentum-control.sock")
	env := setEnv(append([]string(nil), spec.Env...), "ARGENTUM_CONTROL_SOCKET", controlSocket)

	if !hasDebugPort && !hasDebugPipe {
		var err error
		toChromeR, toChromeW, err = os.Pipe()
		if err == nil {
			fromChromeR, fromChromeW, err = os.Pipe()
			if err != nil {
				_ = toChromeR.Close()
				_ = toChromeW.Close()
			} else {
				usePipe = true
				env = setEnv(env, "ARGENTUM_CDP_PIPE", "1")
			}
		}
	}

	cmd := exec.Command(spec.ChromeBin, chromeArgs...)
	cmd.Env = env
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if usePipe {
		cmd.ExtraFiles = []*os.File{toChromeR, fromChromeW}
	}

	if err := cmd.Start(); err != nil {
		if usePipe {
			_ = toChromeR.Close()
			_ = toChromeW.Close()
			_ = fromChromeR.Close()
			_ = fromChromeW.Close()
		}
		fmt.Fprintf(os.Stderr, "argentum: start %s: %v\n", spec.ChromeBin, err)
		return 127
	}
	if usePipe {
		_ = toChromeR.Close()
		_ = fromChromeW.Close()
	}

	var browser *cdp.Browser
	if usePipe {
		browser = cdp.NewBrowserFromPipe(fromChromeR, toChromeW, nil, "")
		pingCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		if _, err := browser.Send(pingCtx, "", "Browser.getVersion", nil); err != nil {
			fmt.Fprintf(os.Stderr, "argentum: CDP pipe handshake failed: %v\n", err)
		}
		cancel()
	}

	var ctrlClient *control.Client
	ctrlCtx, ctrlCancel := context.WithTimeout(context.Background(), 3*time.Second)
	if c, err := control.WaitUntilReady(ctrlCtx, controlSocket, 25*time.Millisecond); err == nil {
		ctrlClient = c
	}
	ctrlCancel()

	// Bind MCP port (default 10787, auto-scanning up to MCPMaxPorts=9).
	// If all candidate ports are occupied, log clearly and keep supervising the browser without crashing it.
	var (
		httpSrv *http.Server
		mcpSrv  *mcp.Server
	)
	ln, boundPort, bindErr := mcp.BindMCPPort(opts.MCPPort, opts.MCPMaxPorts)
	if bindErr != nil {
		fmt.Fprintf(os.Stderr, "argentum: MCP server not started (browser remains running): %v\n", bindErr)
	} else {
		baseURL := fmt.Sprintf("http://127.0.0.1:%d", boundPort)
		mcpURL := baseURL + "/mcp"
		mcpSrv = mcp.NewServer(mcp.ServerConfig{
			Browser:           browser,
			Control:           ctrlClient,
			Port:              boundPort,
			BaseURL:           baseURL,
			Capabilities:      opts.MCPCaps,
			AllowUploadDirs:   opts.MCPAllowUploadDir,
			DownloadDir:       opts.MCPDownloadDir,
			IsolatedByDefault: opts.MCPIsolated,
			Quotas: session.Quotas{
				MaxSessions:     opts.MCPMaxSessions,
				MaxTabsPerAgent: opts.MCPMaxTabsAgent,
				MaxTotalTabs:    opts.MCPMaxTotalTabs,
			},
		})
		httpSrv = &http.Server{Handler: mcpSrv.Handler()}
		_ = mcp.WriteDiscoveryFile(discoveryDir, mcp.DiscoveryInfo{
			PID:           os.Getpid(),
			BrowserPID:    cmd.Process.Pid,
			Port:          boundPort,
			MCPURL:        mcpURL,
			BaseURL:       baseURL,
			ControlSocket: controlSocket,
			StartedAt:     time.Now().UTC(),
		})
		fmt.Fprintf(os.Stderr, "argentum: MCP server listening on %s\n", mcpURL)
		go func() {
			if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintf(os.Stderr, "argentum: MCP HTTP server error: %v\n", err)
			}
		}()
	}

	sigCh := make(chan os.Signal, 2)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM)
	go func() {
		for sig := range sigCh {
			if cmd.Process != nil {
				_ = cmd.Process.Signal(sig)
			}
		}
	}()

	waitErr := cmd.Wait()
	signal.Stop(sigCh)
	close(sigCh)

	if httpSrv != nil {
		mcp.RemoveDiscoveryFile(discoveryDir)
		shutCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = httpSrv.Shutdown(shutCtx)
		cancel()
	}
	if mcpSrv != nil {
		mcpSrv.Close()
	}
	if ctrlClient != nil {
		_ = ctrlClient.Close()
	}
	if browser != nil {
		_ = browser.Close()
	}

	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			return exitErr.ExitCode()
		}
		return 1
	}
	return 0
}
