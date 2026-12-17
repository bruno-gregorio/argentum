package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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

	ensureServer := ensureMCPServerForStdio
	if p := spec.Options.Project; p != nil {
		if err := os.MkdirAll(p.UserDataDir, 0o700); err != nil {
			fmt.Fprintf(os.Stderr, "argentum: %v\n", err)
			os.Exit(1)
		}
		fmt.Fprintf(os.Stderr, "argentum: using project %q from %s\n", p.Name, p.Path)
		ensureServer = ensureProjectForStdio
	}

	if spec.Options.MCPStdio {
		mcpURL, err := ensureServer(exePath, os.Args[1:], spec.Options)
		if err != nil {
			fmt.Fprintf(os.Stderr, "argentum: %v\n", err)
			os.Exit(1)
		}
		ctx, stop := notifyShutdownContext()
		defer stop()
		if err := mcp.RunStdioProxy(ctx, os.Stdin, os.Stdout, mcpURL, spec.Options.MCPAgentID, spec.Options.MCPSessionKey, func() string { return runningMCPURL(ctx, spec.Options) }); err != nil {
			fmt.Fprintf(os.Stderr, "argentum: mcp stdio proxy: %v\n", err)
			os.Exit(1)
		}
		return
	}

	if spec.Options.DisableMCP {
		spec.Args = withStartURLs(spec.Args, spec.Options.Project)
		spec.Args = withHeadlessScreen(withHeadlessFallback(spec.Args, spec.Env, resolveDiscoveryDir(spec.Options), os.Stderr))
		os.Exit(execBrowser(spec))
	}

	code := runWithMCPSidecar(spec)
	os.Exit(code)
}

// runningMCPURL returns the MCP URL of the instance that now runs on the browser data folder, or "".
func runningMCPURL(ctx context.Context, opts LauncherOptions) string {
	info, err := mcp.ReadDiscoveryFile(resolveDiscoveryDir(opts))
	if err != nil || info.Port <= 0 || opts.HasMCPPort && info.Port != opts.MCPPort ||
		mcp.ProbeMCPPort(ctx, info.Port) != mcp.PortLiveArgentum {
		return ""
	}
	return info.MCPURL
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

func shortControlSocketPath() string {
	return filepath.Join(
		os.TempDir(),
		fmt.Sprintf("arg-ctrl-%d-%d.sock", os.Getpid(), time.Now().UnixNano()%1_000_000),
	)
}

func hasArgPrefix(args []string, prefix string) bool {
	for _, a := range args {
		if a == prefix || strings.HasPrefix(a, prefix+"=") {
			return true
		}
	}
	return false
}

func ensureMCPServerForStdio(exePath string, rawArgs []string, opts LauncherOptions) (string, error) {
	targetPort := opts.MCPPort
	if !opts.HasMCPPort && opts.UserDataDir != "" {
		if info, err := mcp.ReadDiscoveryFile(opts.UserDataDir); err == nil && info.Port > 0 {
			if mcp.ProbeMCPPort(context.Background(), info.Port) == mcp.PortLiveArgentum {
				return fmt.Sprintf("http://127.0.0.1:%d/mcp", info.Port), nil
			}
			targetPort = info.Port
		}
	}
	if targetPort <= 0 {
		targetPort = mcp.DefaultMCPPort
	}

	st := mcp.ProbeMCPPort(context.Background(), targetPort)
	if st == mcp.PortLiveArgentum && !opts.NewInstance {
		return fmt.Sprintf("http://127.0.0.1:%d/mcp", targetPort), nil
	}
	if st == mcp.PortOccupiedOther && !opts.NewInstance {
		return "", fmt.Errorf("MCP port %d is already in use by a non-Argentum process (pass --new-instance or --mcp-port=<port>)", targetPort)
	}

	bgArgs := StripStdioProxyFlags(rawArgs)
	if !opts.HasMCPPort {
		bgArgs = append([]string{fmt.Sprintf("--mcp-port=%d", targetPort)}, bgArgs...)
	}
	discDir := opts.UserDataDir
	if opts.NewInstance && discDir == "" {
		if tmpDir, err := os.MkdirTemp("", "argentum-stdio-inst-*"); err == nil {
			discDir = tmpDir
			bgArgs = append([]string{"--user-data-dir=" + tmpDir}, bgArgs...)
		}
	}

	bgCmd := exec.Command(exePath, bgArgs...)
	bgCmd.Stdin = nil
	bgCmd.Stdout = nil
	bgCmd.Stderr = nil
	if err := bgCmd.Start(); err != nil {
		return "", fmt.Errorf("auto-start background instance for --mcp-stdio: %w", err)
	}
	go func() { _ = bgCmd.Wait() }()

	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		if opts.NewInstance && discDir != "" {
			if info, err := mcp.ReadDiscoveryFile(discDir); err == nil && info.Port > 0 {
				if mcp.ProbeMCPPort(context.Background(), info.Port) == mcp.PortLiveArgentum {
					return fmt.Sprintf("http://127.0.0.1:%d/mcp", info.Port), nil
				}
			}
		} else if mcp.ProbeMCPPort(context.Background(), targetPort) == mcp.PortLiveArgentum {
			return fmt.Sprintf("http://127.0.0.1:%d/mcp", targetPort), nil
		}
		time.Sleep(50 * time.Millisecond)
	}
	return "", fmt.Errorf("timed out waiting for auto-started Argentum MCP server on port %d", targetPort)
}

func runWithMCPSidecar(spec LaunchSpec) int {
	opts := spec.Options
	chromeArgs := append([]string(nil), spec.Args...)

	var (
		ln        net.Listener
		boundPort int
		bindErr   error
	)
	if p := opts.Project; p != nil {
		lock, running, err := lockProject(p)
		if err == nil && lock == nil {
			if err = checkRunning(running, opts); err == nil {
				return handOffToRunning(running.Port, chromeArgs, os.Stderr)
			}
		}
		if err != nil {
			fmt.Fprintf(os.Stderr, "argentum: %v\n", err)
			return 1
		}
		defer func() { _ = lock.Close() }()
		// Any free port will do, because clients find the instance through the project.
		port := 0
		if opts.HasMCPPort {
			port = opts.MCPPort
		}
		if ln, boundPort, bindErr = mcp.BindMCPPort(port, 1); bindErr != nil {
			fmt.Fprintf(os.Stderr, "argentum: MCP port %d for project %q is in use: %v\n", port, p.Name, bindErr)
			return 1
		}
		chromeArgs = withStartURLs(chromeArgs, p)
	} else if !opts.NewInstance && opts.MCPPort > 0 {
		switch mcp.ProbeMCPPort(context.Background(), opts.MCPPort) {
		case mcp.PortLiveArgentum:
			return handOffToRunning(opts.MCPPort, chromeArgs, os.Stderr)
		case mcp.PortOccupiedOther:
			fmt.Fprintf(os.Stderr, "argentum: MCP port %d is already in use by a non-Argentum process (pass --new-instance to bump to the next free port or --mcp-port=<port>)\n", opts.MCPPort)
			return 1
		}
		ln, boundPort, bindErr = mcp.BindMCPPort(opts.MCPPort, 1)
		if bindErr != nil {
			if mcp.WaitForLiveArgentum(context.Background(), opts.MCPPort, 5*time.Second) == mcp.PortLiveArgentum {
				return handOffToRunning(opts.MCPPort, chromeArgs, os.Stderr)
			}
			fmt.Fprintf(os.Stderr, "argentum: MCP port %d unavailable: %v\n", opts.MCPPort, bindErr)
			return 1
		}
	} else {
		ln, boundPort, bindErr = mcp.BindMCPPort(opts.MCPPort, opts.MCPMaxPorts)
		if bindErr != nil {
			fmt.Fprintf(os.Stderr, "argentum: MCP server not started (browser remains running): %v\n", bindErr)
		} else if opts.NewInstance && opts.UserDataDir == "" && boundPort > 0 && boundPort != opts.MCPPort {
			opts.UserDataDir = filepath.Join(resolveDiscoveryDir(LauncherOptions{}), fmt.Sprintf("instance-%d", boundPort))
			chromeArgs = append([]string{"--user-data-dir=" + opts.UserDataDir}, chromeArgs...)
		}
	}

	var configFile, settingsID string
	if p := opts.Project; p != nil {
		configFile = p.Path
		var err error
		if settingsID, err = p.SettingsID(); err != nil {
			fmt.Fprintf(os.Stderr, "argentum: %v\n", err)
			return 1
		}
	}
	discoveryDir := resolveDiscoveryDir(opts)
	_ = os.MkdirAll(discoveryDir, 0o755)
	chromeArgs = withHeadlessScreen(withHeadlessFallback(chromeArgs, spec.Env, discoveryDir, os.Stderr))

	if ln != nil {
		chromeArgs = withBlockedMCPPort(chromeArgs, boundPort)
	}

	hasDebugPort := hasArgPrefix(chromeArgs, "--remote-debugging-port")
	hasDebugPipe := hasArgPrefix(chromeArgs, "--remote-debugging-pipe")

	controlSocket := shortControlSocketPath()
	defer func() { _ = os.Remove(controlSocket) }()
	env := setEnv(append([]string(nil), spec.Env...), "ARGENTUM_CONTROL_SOCKET", controlSocket)

	cmd := exec.Command(spec.ChromeBin, chromeArgs...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr

	var (
		pipeHandle *cdpPipeHandle
		usePipe    bool
	)
	if !hasDebugPort && !hasDebugPipe {
		pipeHandle, env, usePipe = setupCDPPipe(cmd, env)
	}
	cmd.Env = env

	if err := cmd.Start(); err != nil {
		if ln != nil {
			_ = ln.Close()
		}
		if usePipe {
			pipeHandle.closeAll()
		}
		fmt.Fprintf(os.Stderr, "argentum: start %s: %v\n", spec.ChromeBin, err)
		return 127
	}
	if usePipe {
		pipeHandle.closeChildEnds()
	}

	var browser *cdp.Browser
	if usePipe {
		fromChromeR, toChromeW := pipeHandle.parentFiles()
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

	var (
		httpSrv *http.Server
		mcpSrv  *mcp.Server
	)
	if ln != nil {
		baseURL := fmt.Sprintf("http://127.0.0.1:%d", boundPort)
		mcpURL := baseURL + "/mcp"
		domDir := ""
		if !opts.MCPDOMOnDisk {
			domDir = makeRAMDir(ramDirs())
		}
		if domDir != "" {
			defer os.RemoveAll(domDir)
		} else {
			domDir = filepath.Join(discoveryDir, "mcp-dom")
		}
		mcpSrv = mcp.NewServer(mcp.ServerConfig{
			Browser:           browser,
			Control:           ctrlClient,
			Port:              boundPort,
			BaseURL:           baseURL,
			AllowUploadDirs:   opts.MCPAllowUploadDir,
			DownloadDir:       opts.MCPDownloadDir,
			DOMMirrorDir:      domDir,
			IsolatedByDefault: opts.MCPIsolated,
			Spoofed:           spec.ConfigJSON != "",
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
			Headless:      hasSwitch(chromeArgs, "headless"),
			ConfigFile:    configFile,
			SettingsID:    settingsID,
			StartedAt:     time.Now().UTC(),
		})
		fmt.Fprintf(os.Stderr, "argentum: MCP server listening on %s\n", mcpURL)
		go func() {
			if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
				fmt.Fprintf(os.Stderr, "argentum: MCP HTTP server error: %v\n", err)
			}
		}()
	}

	stopSignals := forwardSignalsToChild(cmd)
	waitErr := cmd.Wait()
	stopSignals()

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
