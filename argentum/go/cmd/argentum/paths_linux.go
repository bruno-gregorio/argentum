//go:build linux

package main

import (
	"os"
	"path/filepath"
	"strings"
)

func resolveLinuxAppDir(exePath string, envMap map[string]string) string {
	appDir := strings.TrimSpace(envMap["APPDIR"])
	if appDir == "" && exePath != "" {
		appDir = filepath.Clean(filepath.Join(filepath.Dir(exePath), "..", ".."))
	}
	return appDir
}

func resolvePlatformChromeBin(exePath string, envMap map[string]string) string {
	if appDir := resolveLinuxAppDir(exePath, envMap); appDir != "" {
		return filepath.Join(appDir, "usr", "lib", "argentum", "chrome")
	}
	return "chrome"
}

func defaultGeoIPPath(exePath string, envMap map[string]string) string {
	if appDir := resolveLinuxAppDir(exePath, envMap); appDir != "" {
		candidate := filepath.Join(appDir, "usr", "share", "argentum", "GeoLite2-City.mmdb")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	if exePath != "" {
		candidate := filepath.Join(filepath.Dir(exePath), "GeoLite2-City.mmdb")
		if _, err := os.Stat(candidate); err == nil {
			return candidate
		}
	}
	return ""
}

func applyPlatformEnv(exePath string, envMap map[string]string, outEnv []string) []string {
	appDir := resolveLinuxAppDir(exePath, envMap)
	if exePath != "" {
		outEnv = setEnv(outEnv, "CHROME_WRAPPER", exePath)
	} else if appDir != "" {
		outEnv = setEnv(outEnv, "CHROME_WRAPPER", filepath.Join(appDir, "usr", "bin", "argentum"))
	}
	if appDir != "" {
		libDir := filepath.Join(appDir, "usr", "lib", "argentum")
		outEnv = setEnv(outEnv, "LD_LIBRARY_PATH", prependPathList(libDir, envMap["LD_LIBRARY_PATH"]))
	}
	return outEnv
}

