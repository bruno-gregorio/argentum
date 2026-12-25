package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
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

	os.Exit(execBrowser(spec))
}
