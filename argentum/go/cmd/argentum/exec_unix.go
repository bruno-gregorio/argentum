//go:build unix

package main

import "syscall"

func execBrowser(spec LaunchSpec) int {
	argv := append([]string{spec.ChromeBin}, spec.Args...)
	if err := syscall.Exec(spec.ChromeBin, argv, spec.Env); err != nil {
		return execFail(spec.ChromeBin, err)
	}
	return 0
}

