package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/project"
)

// projectStartTimeout covers a cold start from a slow disk.
const projectStartTimeout = 30 * time.Second

var errLocked = errors.New("already locked")

// applyProject replaces --config, or a config file found in workDir, with the flags it stands
// for. Typed flags stay last so they win, except with --mcp-stdio: an MCP client set up for all
// projects passes the same flags everywhere, so a file found there wins over them.
func applyProject(args []string, workDir string) (out []string, p *project.Config, headed bool, err error) {
	ref, asked := "", false
	var rest []string
	for i := 0; i < len(args); i++ {
		switch arg := args[i]; {
		case arg == "--":
			rest = append(rest, args[i:]...)
			i = len(args)
		case arg == "--headed":
			headed = true
		case arg == "--config":
			if i+1 >= len(args) {
				return nil, nil, false, errors.New("--config needs a file")
			}
			i++
			ref, asked = args[i], true
		case strings.HasPrefix(arg, "--config="):
			ref, asked = strings.TrimPrefix(arg, "--config="), true
		default:
			rest = append(rest, arg)
		}
	}

	ownData := hasSwitch(rest, "user-data-dir", "new-instance")
	stdio := hasSwitch(rest, "mcp-stdio")
	switch {
	case asked && ownData:
		return nil, nil, false, errors.New("--config cannot be combined with --user-data-dir or --new-instance")
	case asked:
		p, err = project.Load(ref)
	case (!ownData || stdio) && workDir != "" && !hasSwitch(rest, "type", "version", "product-version", "help"):
		p, err = project.Discover(workDir)
	}
	if err != nil {
		return nil, nil, false, err
	}
	if p != nil {
		if stdio && !asked {
			rest = withoutProjectSettings(rest)
		}
		rest = append(p.Args(), rest...)
	}
	if headed {
		kept := rest[:0:0]
		for i, arg := range rest {
			if arg == "--" {
				kept = append(kept, rest[i:]...)
				break
			}
			if !hasSwitch([]string{arg}, "headless") {
				kept = append(kept, arg)
			}
		}
		rest = kept
	}
	return rest, p, headed, nil
}

// projectSettings are the flags that a config file has a setting for. The value tells whether the
// flag can take its value from the next argument.
var projectSettings = map[string]bool{
	"user-data-dir": false, "new-instance": false, "headless": false, "window-size": false,
	"screen-info": false, "proxy-server": false, "disable-mcp": false, "mcp-isolated": false, "mcp-dom-on-disk": false,
	"mcp-port": true, "mcp-max-ports": true, "mcp-allow-upload-dir": true, "mcp-download-dir": true,
	"mcp-max-sessions": true, "mcp-max-tabs-per-agent": true, "mcp-max-total-tabs": true,
	"argentum-profile": false, "argentum-os": true, "argentum-seed": true,
	"argentum-fingerprint-config": true, "argentum-proxy": true,
	"argentum-geoip": false, "argentum-geoip-db": true,
}

// withoutProjectSettings drops the flags that a project's file decides.
func withoutProjectSettings(args []string) []string {
	var out []string
	for i := 0; i < len(args); i++ {
		if args[i] == "--" {
			return append(out, args[i:]...)
		}
		name, _, hasValue := strings.Cut(strings.TrimLeft(args[i], "-"), "=")
		nextIsValue, drop := projectSettings[name]
		if !drop || !strings.HasPrefix(args[i], "-") {
			out = append(out, args[i])
		} else if nextIsValue && !hasValue {
			i++
		}
	}
	return out
}

// withProjectScreen sizes the headless monitor to match the project, or the spoofed computer.
func withProjectScreen(args []string, p *project.Config, spoofed *config.MaskConfig) []string {
	var w, h, taskbar int
	scale := 1.0
	switch {
	case hasSwitch(args, "screen-info", "ozone-override-screen-size"):
		return args
	case spoofed != nil && spoofed.Screen.Width > 0 && spoofed.Screen.Height > 0:
		s := spoofed.Screen
		w, h, taskbar = s.Width, s.Height, max(s.Height-s.AvailHeight, 0)
		if s.DevicePixelRatio >= 0.5 {
			scale = s.DevicePixelRatio
		}
	case p.Screen != nil:
		w, h, scale = p.Screen.Width, p.Screen.Height, p.Screen.Scale
	default:
		return args
	}
	physical := func(v int) int { return int(float64(v)*scale + 0.5) }
	info := fmt.Sprintf("--screen-info={%dx%d devicePixelRatio=%g workAreaBottom=%d}",
		physical(w), physical(h), scale, physical(taskbar))
	return append([]string{info}, args...)
}

// withExtensions loads the extensions that the user's extensions file and the project turn on, next to
// any from --load-extension. Chromium only reads the last --load-extension, so there must be one.
func withExtensions(args []string, p *project.Config) ([]string, error) {
	if hasSwitch(args, "type", "version", "product-version", "help") {
		return args, nil
	}
	var paths []string
	if p != nil {
		paths = slices.Clone(p.LoadExtensions)
	} else {
		var err error
		if paths, err = project.EnabledExtensions(nil); err != nil {
			return nil, err
		}
	}
	if len(paths) == 0 {
		return args, nil
	}
	var rest []string
	for i, arg := range args {
		if arg == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		typed, ok := strings.CutPrefix(arg, "--load-extension=")
		if !ok {
			rest = append(rest, arg)
			continue
		}
		for _, path := range strings.Split(typed, ",") {
			if path != "" && !slices.Contains(paths, path) {
				paths = append(paths, path)
			}
		}
	}
	return append([]string{"--load-extension=" + strings.Join(paths, ",")}, rest...), nil
}

// withStartURLs opens the project's pages when the command line names none.
func withStartURLs(args []string, p *project.Config) []string {
	if p == nil || len(urlsFromArgs(args)) > 0 {
		return args
	}
	return append(args, p.StartURLs...)
}

// lockProject makes this process the only one running the project. If another already is, it returns
// that instance and no lock. One that is still starting or stopping is waited for.
func lockProject(p *project.Config) (*os.File, mcp.DiscoveryInfo, error) {
	path := filepath.Join(p.UserDataDir, "argentum-instance.lock")
	for deadline := time.Now().Add(projectStartTimeout); ; time.Sleep(50 * time.Millisecond) {
		lock, err := openLocked(path)
		if err == nil {
			return lock, mcp.DiscoveryInfo{}, nil
		}
		if !errors.Is(err, errLocked) {
			return nil, mcp.DiscoveryInfo{}, fmt.Errorf("lock project %q: %w", p.Name, err)
		}
		if info, ok := mcp.LiveInstance(context.Background(), p.UserDataDir); ok {
			return nil, info, nil
		}
		if time.Now().After(deadline) {
			return nil, mcp.DiscoveryInfo{}, fmt.Errorf("project %q is locked by an instance that does not answer", p.Name)
		}
	}
}

// checkRunning rejects a running instance that cannot do what was asked. Chromium allows one browser
// per data folder, so other settings need that browser to close first.
func checkRunning(info mcp.DiscoveryInfo, opts LauncherOptions) error {
	p := opts.Project
	id, err := p.SettingsID()
	if err != nil {
		return err
	}
	if info.SettingsID != id {
		return fmt.Errorf("%q is already running with different settings, from %s; use another name in %s, or stop process %d first",
			p.Name, info.ConfigFile, p.Path, info.PID)
	}
	if opts.Headed && info.Headless {
		return fmt.Errorf("project %q is already running without a window; stop process %d first", p.Name, info.PID)
	}
	return nil
}

// waitForProject waits for a background start to be reachable. exited reports how that process ended:
// it ends well when another process started the project first.
func waitForProject(p *project.Config, exited <-chan error) (mcp.DiscoveryInfo, error) {
	for deadline := time.Now().Add(projectStartTimeout); time.Now().Before(deadline); {
		if info, ok := mcp.LiveInstance(context.Background(), p.UserDataDir); ok {
			return info, nil
		}
		select {
		case err := <-exited:
			if err != nil {
				return mcp.DiscoveryInfo{}, fmt.Errorf("project %q failed to start (%w); run `argentum --config=%s` to see why", p.Name, err, p.Path)
			}
			exited = nil
		case <-time.After(50 * time.Millisecond):
		}
	}
	return mcp.DiscoveryInfo{}, fmt.Errorf("timed out waiting for project %q", p.Name)
}

// ensureProjectForStdio returns the MCP URL of the project's instance, starting it if needed.
func ensureProjectForStdio(exePath string, rawArgs []string, opts LauncherOptions) (string, error) {
	p := opts.Project
	if opts.DisableMCP {
		return "", fmt.Errorf("the MCP server is disabled for project %q", p.Name)
	}
	info, ok := mcp.LiveInstance(context.Background(), p.UserDataDir)
	if !ok {
		if !hasSwitch(rawArgs, "config") {
			rawArgs = withoutProjectSettings(rawArgs) // The new process has no --mcp-stdio to tell it.
		}
		cmd := exec.Command(exePath, StripStdioProxyFlags(rawArgs)...)
		if err := cmd.Start(); err != nil {
			return "", fmt.Errorf("start project %q: %w", p.Name, err)
		}
		exited := make(chan error, 1)
		go func() { exited <- cmd.Wait() }()
		var err error
		if info, err = waitForProject(p, exited); err != nil {
			return "", err
		}
	}
	if err := checkRunning(info, opts); err != nil {
		return "", err
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", info.Port), nil
}
