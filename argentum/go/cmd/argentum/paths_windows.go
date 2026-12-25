//go:build windows

package main

import (
	"os"
	"path/filepath"
)

func resolvePlatformChromeBin(exePath string, _ map[string]string) string {
	if exePath != "" {
		return filepath.Join(filepath.Dir(exePath), "chrome.exe")
	}
	return "chrome.exe"
}

func defaultGeoIPPath(exePath string, _ map[string]string) string {
	if exePath == "" {
		return ""
	}
	candidate := filepath.Join(filepath.Dir(exePath), "GeoLite2-City.mmdb")
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return ""
}

func applyPlatformEnv(_ string, _ map[string]string, outEnv []string) []string {
	return outEnv
}

