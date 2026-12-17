//go:build unix

package main

import (
	"os"
	"os/exec"
)

type cdpPipeHandle struct {
	toChromeR   *os.File
	toChromeW   *os.File
	fromChromeR *os.File
	fromChromeW *os.File
}

func setupCDPPipe(cmd *exec.Cmd, env []string) (*cdpPipeHandle, []string, bool) {
	toChromeR, toChromeW, err := os.Pipe()
	if err != nil {
		return nil, env, false
	}
	fromChromeR, fromChromeW, err := os.Pipe()
	if err != nil {
		_ = toChromeR.Close()
		_ = toChromeW.Close()
		return nil, env, false
	}
	env = setEnv(env, "ARGENTUM_CDP_PIPE", "1")
	cmd.ExtraFiles = []*os.File{toChromeR, fromChromeW}
	return &cdpPipeHandle{
		toChromeR:   toChromeR,
		toChromeW:   toChromeW,
		fromChromeR: fromChromeR,
		fromChromeW: fromChromeW,
	}, env, true
}

func (p *cdpPipeHandle) closeAll() {
	if p == nil {
		return
	}
	_ = p.toChromeR.Close()
	_ = p.toChromeW.Close()
	_ = p.fromChromeR.Close()
	_ = p.fromChromeW.Close()
}

func (p *cdpPipeHandle) closeChildEnds() {
	if p == nil {
		return
	}
	_ = p.toChromeR.Close()
	_ = p.fromChromeW.Close()
}

func (p *cdpPipeHandle) parentFiles() (readFromChrome *os.File, writeToChrome *os.File) {
	return p.fromChromeR, p.toChromeW
}
