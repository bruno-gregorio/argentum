package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/geoip"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
)

// LauncherOptions holds parsed --argentum-* flags stripped before exec-ing Chrome.
type LauncherOptions struct {
	EnableProfile bool
	HasOS         bool
	OS            string
	HasSeed       bool
	Seed          int64
	ConfigSource  string
	EnableGeoIP   bool
	GeoIPDB       string
	Proxy         string
	PrintConfig   bool
	ChromeBin     string
}

// LaunchSpec is the resolved command, argv, env, and optional config output.
type LaunchSpec struct {
	ChromeBin   string
	Args        []string
	Env         []string
	PrintConfig bool
	ConfigJSON  string
}

// ParseFlags separates Argentum launcher flags from passthrough Chrome arguments.
func ParseFlags(args []string) (LauncherOptions, []string, error) {
	var opts LauncherOptions
	chromeArgs := make([]string, 0, len(args))

	readValue := func(i int, prefix string) (string, int, error) {
		arg := args[i]
		if strings.HasPrefix(arg, prefix+"=") {
			return strings.TrimPrefix(arg, prefix+"="), i, nil
		}
		if i+1 >= len(args) {
			return "", i, fmt.Errorf("%s requires a value", prefix)
		}
		return args[i+1], i + 1, nil
	}

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--argentum-profile":
			opts.EnableProfile = true
		case arg == "--argentum-geoip":
			opts.EnableGeoIP = true
		case arg == "--argentum-print-config":
			opts.PrintConfig = true
		case arg == "--argentum-os" || strings.HasPrefix(arg, "--argentum-os="):
			val, nextI, err := readValue(i, "--argentum-os")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.HasOS = true
			opts.OS = val
			opts.EnableProfile = true
		case arg == "--argentum-seed" || strings.HasPrefix(arg, "--argentum-seed="):
			val, nextI, err := readValue(i, "--argentum-seed")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			seed, err := strconv.ParseInt(strings.TrimSpace(val), 10, 64)
			if err != nil {
				return opts, nil, fmt.Errorf("invalid --argentum-seed %q: %w", val, err)
			}
			opts.HasSeed = true
			opts.Seed = seed
			opts.EnableProfile = true
		case arg == "--argentum-config" || strings.HasPrefix(arg, "--argentum-config="):
			val, nextI, err := readValue(i, "--argentum-config")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.ConfigSource = val
		case arg == "--argentum-geoip-db" || strings.HasPrefix(arg, "--argentum-geoip-db="):
			val, nextI, err := readValue(i, "--argentum-geoip-db")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.GeoIPDB = val
		case arg == "--argentum-proxy" || strings.HasPrefix(arg, "--argentum-proxy="):
			val, nextI, err := readValue(i, "--argentum-proxy")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.Proxy = val
		case arg == "--argentum-chrome-bin" || strings.HasPrefix(arg, "--argentum-chrome-bin="):
			val, nextI, err := readValue(i, "--argentum-chrome-bin")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.ChromeBin = val
		default:
			if strings.HasPrefix(arg, "--proxy-server=") && opts.Proxy == "" {
				opts.Proxy = strings.TrimPrefix(arg, "--proxy-server=")
			}
			chromeArgs = append(chromeArgs, arg)
		}
	}

	return opts, chromeArgs, nil
}

// PrepareLaunch resolves environment variables, optional profile generation/GeoIP, and exec target.
func PrepareLaunch(
	ctx context.Context,
	exePath string,
	args []string,
	baseEnv []string,
	ipEndpoints []string,
) (LaunchSpec, error) {
	opts, chromeArgs, err := ParseFlags(args)
	if err != nil {
		return LaunchSpec{}, err
	}

	envMap := envToMap(baseEnv)

	appDir := strings.TrimSpace(envMap["APPDIR"])
	if appDir == "" && exePath != "" {
		appDir = filepath.Clean(filepath.Join(filepath.Dir(exePath), "..", ".."))
	}

	chromeBin := strings.TrimSpace(opts.ChromeBin)
	if chromeBin == "" {
		chromeBin = strings.TrimSpace(envMap["ARGENTUM_CHROME_BIN"])
	}
	if chromeBin == "" {
		if appDir != "" {
			chromeBin = filepath.Join(appDir, "usr", "lib", "argentum", "chrome")
		} else {
			chromeBin = "chrome"
		}
	}

	outEnv := make([]string, len(baseEnv))
	copy(outEnv, baseEnv)

	if exePath != "" {
		outEnv = setEnv(outEnv, "CHROME_WRAPPER", exePath)
	} else if appDir != "" {
		outEnv = setEnv(outEnv, "CHROME_WRAPPER", filepath.Join(appDir, "usr", "bin", "argentum"))
	}

	if appDir != "" {
		libDir := filepath.Join(appDir, "usr", "lib", "argentum")
		outEnv = setEnv(outEnv, "LD_LIBRARY_PATH", prependPathList(libDir, envMap["LD_LIBRARY_PATH"]))
	}

	wantsConfig := opts.EnableProfile ||
		opts.HasOS ||
		opts.HasSeed ||
		opts.ConfigSource != "" ||
		opts.EnableGeoIP ||
		envMap["ARGENTUM_AUTO_PROFILE"] == "1"

	var resolvedJSON string
	if wantsConfig {
		cfg, err := resolveMaskConfig(opts, envMap)
		if err != nil {
			return LaunchSpec{}, err
		}
		if opts.EnableGeoIP {
			dbPath := firstNonEmpty(
				opts.GeoIPDB,
				envMap["ARGENTUM_GEOIP_DB"],
				defaultGeoIPPath(appDir),
			)
			if dbPath == "" {
				return LaunchSpec{}, errors.New("--argentum-geoip requires --argentum-geoip-db or ARGENTUM_GEOIP_DB")
			}
			db, err := geoip.Open(dbPath)
			if err != nil {
				return LaunchSpec{}, fmt.Errorf("open GeoIP database %s: %w", dbPath, err)
			}
			geoCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			res, err := geoip.LookupAndResolve(geoCtx, db, opts.Proxy, ipEndpoints)
			if err != nil {
				return LaunchSpec{}, fmt.Errorf("geoip resolve: %w", err)
			}
			geoip.ApplyToConfig(&cfg, res)
		}
		resolvedJSON, err = cfg.MarshalJSONString()
		if err != nil {
			return LaunchSpec{}, fmt.Errorf("marshal ARGENTUM_CONFIG: %w", err)
		}
		outEnv = setEnv(outEnv, "ARGENTUM_CONFIG", resolvedJSON)
	} else {
		resolvedJSON = envMap["ARGENTUM_CONFIG"]
	}

	return LaunchSpec{
		ChromeBin:   chromeBin,
		Args:        chromeArgs,
		Env:         outEnv,
		PrintConfig: opts.PrintConfig,
		ConfigJSON:  resolvedJSON,
	}, nil
}

func resolveMaskConfig(opts LauncherOptions, envMap map[string]string) (config.MaskConfig, error) {
	if opts.ConfigSource != "" {
		return loadMaskConfigSource(opts.ConfigSource)
	}
	if !opts.EnableProfile && !opts.HasOS && !opts.HasSeed && envMap["ARGENTUM_CONFIG"] != "" {
		return loadMaskConfigSource(envMap["ARGENTUM_CONFIG"])
	}
	return profile.Generate(profile.Options{
		OS:   opts.OS,
		Seed: opts.Seed,
	})
}

func loadMaskConfigSource(raw string) (config.MaskConfig, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return config.MaskConfig{}, errors.New("empty config source")
	}
	data := []byte(trimmed)
	if !strings.HasPrefix(trimmed, "{") {
		fileBytes, err := os.ReadFile(trimmed)
		if err != nil {
			return config.MaskConfig{}, fmt.Errorf("read config file %s: %w", trimmed, err)
		}
		data = fileBytes
	}
	var cfg config.MaskConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return config.MaskConfig{}, fmt.Errorf("decode MaskConfig JSON: %w", err)
	}
	return cfg, nil
}

func defaultGeoIPPath(appDir string) string {
	if appDir == "" {
		return ""
	}
	candidate := filepath.Join(appDir, "usr", "share", "argentum", "GeoLite2-City.mmdb")
	if _, err := os.Stat(candidate); err == nil {
		return candidate
	}
	return ""
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

func prependPathList(entry, existing string) string {
	if existing == "" {
		return entry
	}
	parts := strings.Split(existing, ":")
	for _, p := range parts {
		if p == entry {
			return existing
		}
	}
	return entry + ":" + existing
}

func envToMap(env []string) map[string]string {
	m := make(map[string]string, len(env))
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			m[k] = v
		}
	}
	return m
}

func setEnv(env []string, key, val string) []string {
	prefix := key + "="
	for i, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			env[i] = prefix + val
			return env
		}
	}
	return append(env, prefix+val)
}

