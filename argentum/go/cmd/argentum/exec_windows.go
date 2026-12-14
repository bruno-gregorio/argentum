//go:build windows

package main

import (
	"errors"
	"os"
	"os/exec"
)

func execBrowser(spec LaunchSpec) int {
	cmd := exec.Command(spec.ChromeBin, spec.Args...)
	cmd.Env = spec.Env
	cmd.Stdin = os.Stdin
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			return exitErr.ExitCode()
		}
		return execFail(spec.ChromeBin, err)
	}
	return 0
}

