//go:build !linux

package main

func ramDirs() []string { return nil }

// makeRAMDir returns "": other systems have no folder in RAM by default.
func makeRAMDir([]string) string { return "" }
