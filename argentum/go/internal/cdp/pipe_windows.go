//go:build windows

package cdp

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"time"
	"unsafe"
)

var (
	kernel32DLL           = syscall.NewLazyDLL("kernel32.dll")
	procSetHandleInfoPipe = kernel32DLL.NewProc("SetHandleInformation")
)

const handleFlagInherit uintptr = 0x00000001

func setHandleInheritable(h syscall.Handle) error {
	r1, _, err := procSetHandleInfoPipe.Call(uintptr(h), handleFlagInherit, handleFlagInherit)
	if r1 == 0 {
		return err
	}
	return nil
}

// LaunchPipe starts the browser binary with --remote-debugging-io-pipes on Windows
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

	sa := syscall.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		InheritHandle: 0,
	}
	var toR, toW, fromR, fromW syscall.Handle
	if err := syscall.CreatePipe(&toR, &toW, &sa, 0); err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("create to-chrome pipe: %w", err)
	}
	if err := syscall.CreatePipe(&fromR, &fromW, &sa, 0); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("create from-chrome pipe: %w", err)
	}
	if err := setHandleInheritable(toR); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		_ = syscall.CloseHandle(fromR)
		_ = syscall.CloseHandle(fromW)
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("mark to-chrome read handle inheritable: %w", err)
	}
	if err := setHandleInheritable(fromW); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		_ = syscall.CloseHandle(fromR)
		_ = syscall.CloseHandle(fromW)
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("mark from-chrome write handle inheritable: %w", err)
	}

	args := append(
		[]string{fmt.Sprintf("--remote-debugging-io-pipes=%d,%d", uint32(toR), uint32(fromW))},
		buildPipeArgs(userDataDir, opts)...,
	)
	cmd := exec.Command(opts.BinaryPath, args...)
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{
		AdditionalInheritedHandles: []syscall.Handle{toR, fromW},
	}

	if err := cmd.Start(); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		_ = syscall.CloseHandle(fromR)
		_ = syscall.CloseHandle(fromW)
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("start browser %s: %w", opts.BinaryPath, err)
	}

	_ = syscall.CloseHandle(toR)
	_ = syscall.CloseHandle(fromW)

	fromChromeR := os.NewFile(uintptr(fromR), "from-chrome-pipe")
	toChromeW := os.NewFile(uintptr(toW), "to-chrome-pipe")
	return finishPipeLaunch(ctx, cmd, fromChromeR, toChromeW, userDataDir, timeout)
}
