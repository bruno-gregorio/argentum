//go:build !linux

package main

// missingDisplay only applies to Linux, where a session may have no display.
func missingDisplay(_ []string, _ map[string]string) string { return "" }
