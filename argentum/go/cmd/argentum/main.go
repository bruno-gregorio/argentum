package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"syscall"
)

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

	argv := append([]string{spec.ChromeBin}, spec.Args...)
	if err := syscall.Exec(spec.ChromeBin, argv, spec.Env); err != nil {
		fmt.Fprintf(os.Stderr, "argentum: exec %s: %v\n", spec.ChromeBin, err)
		os.Exit(127)
	}
}

