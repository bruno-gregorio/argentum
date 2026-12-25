//go:build darwin

package main

import (
	"os"
	"path/filepath"
)

func resolvePlatformChromeBin(exePath string, _ map[string]string) string {
	if exePath != "" {
		dir := filepath.Dir(exePath)
		for _, name := range []string{"ArgentumBrowser", "Chromium", "chrome"} {
			candidate := filepath.Join(dir, name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() {
				return candidate
			}
		}
		if filepath.Base(dir) == "MacOS" {
			return filepath.Join(dir, "ArgentumBrowser")
		}
	}
	return "chrome"
}

func defaultGeoIPPath(exePath string, _ map[string]string) string {
	if exePath == "" {
		return ""
	}
	dir := filepath.Dir(exePath)
	for _, candidate := range []string{
		filepath.Join(dir, "..", "Resources", "GeoLite2-City.mmdb"),
		filepath.Join(dir, "GeoLite2-City.mmdb"),
	} {
		if _, err := os.Stat(candidate); err == nil {
			return filepath.Clean(candidate)
		}
	}
	return ""
}

func applyPlatformEnv(exePath string, _ map[string]string, outEnv []string) []string {
	if exePath != "" {
		outEnv = setEnv(outEnv, "CHROME_WRAPPER", exePath)
	}
	return outEnv
}

