//go:build unix

package cdp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"time"
)

// LaunchPipe starts the browser binary with --remote-debugging-pipe (inherited FDs 3/4)
// and no open debugging TCP port.
func LaunchPipe(ctx context.Context, opts LaunchOptions) (*Browser, error) {
	if opts.BinaryPath == "" {
		return nil, errors.New("BinaryPath is required")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	userDataDir, err := os.MkdirTemp("", "argentum-cdp-pipe-*")
	if err != nil {
		return nil, fmt.Errorf("create temp user-data-dir: %w", err)
	}

	toChromeR, toChromeW, err := os.Pipe()
	if err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("create to-chrome pipe: %w", err)
	}
	fromChromeR, fromChromeW, err := os.Pipe()
	if err != nil {
		_ = toChromeR.Close()
		_ = toChromeW.Close()
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("create from-chrome pipe: %w", err)
	}

	args := buildPipeArgs(userDataDir, opts)
	cmd := exec.Command(opts.BinaryPath, args...)
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}
	// FD 3 = Chromium reads commands; FD 4 = Chromium writes responses/events.
	cmd.ExtraFiles = []*os.File{toChromeR, fromChromeW}

	if err := cmd.Start(); err != nil {
		_ = toChromeR.Close()
		_ = toChromeW.Close()
		_ = fromChromeR.Close()
		_ = fromChromeW.Close()
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("start browser %s: %w", opts.BinaryPath, err)
	}

	// Close child ends in parent so EOF propagates cleanly on exit.
	_ = toChromeR.Close()
	_ = fromChromeW.Close()

	return finishPipeLaunch(ctx, cmd, fromChromeR, toChromeW, userDataDir, timeout)
}
