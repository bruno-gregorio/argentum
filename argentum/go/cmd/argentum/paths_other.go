//go:build !linux && !darwin && !windows

package main

func resolvePlatformChromeBin(_ string, _ map[string]string) string {
	return "chrome"
}

func defaultGeoIPPath(_ string, _ map[string]string) string {
	return ""
}

func applyPlatformEnv(exePath string, _ map[string]string, outEnv []string) []string {
	if exePath != "" {
		outEnv = setEnv(outEnv, "CHROME_WRAPPER", exePath)
	}
	return outEnv
}

