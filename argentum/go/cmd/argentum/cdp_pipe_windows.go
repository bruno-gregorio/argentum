//go:build windows

package main

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

var (
	kernel32DLL            = syscall.NewLazyDLL("kernel32.dll")
	procSetHandleInfoChild = kernel32DLL.NewProc("SetHandleInformation")
)

const handleFlagInherit uintptr = 0x00000001

type cdpPipeHandle struct {
	toChromeR   syscall.Handle
	toChromeW   *os.File
	fromChromeR *os.File
	fromChromeW syscall.Handle
}

func setHandleInheritable(h syscall.Handle) error {
	r1, _, err := procSetHandleInfoChild.Call(uintptr(h), handleFlagInherit, handleFlagInherit)
	if r1 == 0 {
		return err
	}
	return nil
}

func setupCDPPipe(cmd *exec.Cmd, env []string) (*cdpPipeHandle, []string, bool) {
	sa := syscall.SecurityAttributes{
		Length:        uint32(unsafe.Sizeof(syscall.SecurityAttributes{})),
		InheritHandle: 0,
	}
	var toR, toW, fromR, fromW syscall.Handle
	if err := syscall.CreatePipe(&toR, &toW, &sa, 0); err != nil {
		return nil, env, false
	}
	if err := syscall.CreatePipe(&fromR, &fromW, &sa, 0); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		return nil, env, false
	}
	if err := setHandleInheritable(toR); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		_ = syscall.CloseHandle(fromR)
		_ = syscall.CloseHandle(fromW)
		return nil, env, false
	}
	if err := setHandleInheritable(fromW); err != nil {
		_ = syscall.CloseHandle(toR)
		_ = syscall.CloseHandle(toW)
		_ = syscall.CloseHandle(fromR)
		_ = syscall.CloseHandle(fromW)
		return nil, env, false
	}

	env = setEnv(env, "ARGENTUM_CDP_PIPE_HANDLES", fmt.Sprintf("%d,%d", uint32(toR), uint32(fromW)))
	cmd.SysProcAttr = &syscall.SysProcAttr{
		AdditionalInheritedHandles: []syscall.Handle{toR, fromW},
	}

	return &cdpPipeHandle{
		toChromeR:   toR,
		toChromeW:   os.NewFile(uintptr(toW), "to-chrome-pipe"),
		fromChromeR: os.NewFile(uintptr(fromR), "from-chrome-pipe"),
		fromChromeW: fromW,
	}, env, true
}

func (p *cdpPipeHandle) closeAll() {
	if p == nil {
		return
	}
	_ = syscall.CloseHandle(p.toChromeR)
	_ = syscall.CloseHandle(p.fromChromeW)
	_ = p.toChromeW.Close()
	_ = p.fromChromeR.Close()
}

func (p *cdpPipeHandle) closeChildEnds() {
	if p == nil {
		return
	}
	_ = syscall.CloseHandle(p.toChromeR)
	_ = syscall.CloseHandle(p.fromChromeW)
}

func (p *cdpPipeHandle) parentFiles() (readFromChrome *os.File, writeToChrome *os.File) {
	return p.fromChromeR, p.toChromeW
}
