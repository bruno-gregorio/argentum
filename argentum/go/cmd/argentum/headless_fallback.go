package main

import (
	"fmt"
	"io"
	"strings"
)

// hasSwitch reports whether Chromium would see any of the named switches. Like
// Chromium, it accepts one or two dashes and stops at a bare "--".
func hasSwitch(args []string, names ...string) bool {
	for _, name := range names {
		if _, ok := switchValue(args, name); ok {
			return true
		}
	}
	return false
}

// switchValue returns the last value given for a Chromium switch.
func switchValue(args []string, name string) (value string, found bool) {
	for _, arg := range args {
		if arg == "--" {
			break
		}
		trimmed := strings.TrimPrefix(strings.TrimPrefix(arg, "-"), "-")
		if trimmed == arg {
			continue
		}
		if key, val, _ := strings.Cut(trimmed, "="); key == name {
			value, found = val, true
		}
	}
	return value, found
}

// withHeadlessFallback switches to headless when no usable display is found,
// since Chromium would otherwise crash or wait forever for one. An explicit
// --ozone-platform opts out. defaultUserDataDir keeps the regular profile:
// headless Chromium goes Incognito when --user-data-dir is absent.
func withHeadlessFallback(args, env []string, defaultUserDataDir string, log io.Writer) []string {
	if hasSwitch(args, "headless", "ozone-platform", "type", "version", "product-version", "help") {
		return args
	}
	envMap := envToMap(env)
	reason := missingDisplay(args, envMap)
	if reason == "" {
		return args
	}
	fmt.Fprintf(log, "argentum: %s; starting headless (pass --ozone-platform=wayland or x11 to force a window)\n", reason)

	extra := []string{"--headless=new"}
	if !hasSwitch(args, "user-data-dir") {
		extra = append(extra, "--user-data-dir="+firstNonEmpty(envMap["CHROME_USER_DATA_DIR"], defaultUserDataDir))
	}
	return append(extra, args...)
}

// withHeadlessScreen replaces Chromium's 800x600 headless screen, which makes
// sites serve small layouts, with a common desktop size.
func withHeadlessScreen(args []string) []string {
	if !hasSwitch(args, "headless") || hasSwitch(args, "screen-info", "ozone-override-screen-size", "type") {
		return args
	}
	return append([]string{"--screen-info={1920x1080}"}, args...)
}
