package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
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
// for. Typed flags stay last so they win.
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
	switch {
	case asked && ownData:
		return nil, nil, false, errors.New("--config cannot be combined with --user-data-dir or --new-instance")
	case asked:
		p, err = project.Load(ref)
	case !ownData && workDir != "" && !hasSwitch(rest, "type", "version", "product-version", "help"):
		p, err = project.Discover(workDir)
	}
	if err != nil {
		return nil, nil, false, err
	}
	if p != nil {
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

// checkRunning rejects a running instance that cannot do what was asked, and mentions when it was
// started by another project with the same name, whose settings then apply.
func checkRunning(info mcp.DiscoveryInfo, opts LauncherOptions, log io.Writer) error {
	if opts.Headed && info.Headless {
		return fmt.Errorf("project %q is already running without a window; stop process %d first", opts.Project.Name, info.PID)
	}
	if info.ConfigFile != opts.Project.Path {
		_, _ = fmt.Fprintf(log, "argentum: joining project %q, already running with the settings from %s\n", opts.Project.Name, info.ConfigFile)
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
	if err := checkRunning(info, opts, os.Stderr); err != nil {
		return "", err
	}
	return fmt.Sprintf("http://127.0.0.1:%d/mcp", info.Port), nil
}
