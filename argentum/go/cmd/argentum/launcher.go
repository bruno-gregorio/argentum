package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/geoip"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/project"
)

// LauncherOptions holds parsed --argentum-* and --mcp-* flags stripped before exec-ing Chrome.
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
	UserDataDir   string

	DisableMCP        bool
	MCPPort           int
	HasMCPPort        bool
	MCPMaxPorts       int
	MCPAllowUploadDir []string
	MCPDownloadDir    string
	MCPMaxSessions    int
	MCPMaxTabsAgent   int
	MCPMaxTotalTabs   int
	MCPStdio          bool
	MCPIsolated       bool
	MCPDOMOnDisk      bool
	NewInstance       bool
	MCPAgentID        string
	MCPSessionKey     string

	Project *project.Config
	Headed  bool
}

// LaunchSpec is the resolved command, argv, env, and optional config output.
type LaunchSpec struct {
	ChromeBin   string
	Args        []string
	Env         []string
	PrintConfig bool
	ConfigJSON  string
	Options     LauncherOptions
}

// ParseFlags separates Argentum launcher flags from passthrough Chrome arguments.
func ParseFlags(args []string) (LauncherOptions, []string, error) {
	opts := LauncherOptions{
		MCPPort:     10787,
		MCPMaxPorts: 9,
	}
	chromeArgs := make([]string, 0, len(args))
	chromeProxy := ""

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
		case arg == "--argentum-fingerprint-config" || strings.HasPrefix(arg, "--argentum-fingerprint-config="):
			val, nextI, err := readValue(i, "--argentum-fingerprint-config")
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
		case arg == "--disable-mcp":
			opts.DisableMCP = true
		case arg == "--mcp-stdio":
			opts.MCPStdio = true
		case arg == "--mcp-isolated":
			opts.MCPIsolated = true
		case arg == "--mcp-dom-on-disk":
			opts.MCPDOMOnDisk = true
		case arg == "--new-instance":
			opts.NewInstance = true
		case arg == "--mcp-port" || strings.HasPrefix(arg, "--mcp-port="):
			val, nextI, err := readValue(i, "--mcp-port")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			p, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || p < 0 || p > 65535 {
				return opts, nil, fmt.Errorf("invalid --mcp-port %q", val)
			}
			opts.MCPPort = p
			opts.HasMCPPort = true
		case arg == "--mcp-max-ports" || strings.HasPrefix(arg, "--mcp-max-ports="):
			val, nextI, err := readValue(i, "--mcp-max-ports")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 1 || n > 1000 {
				return opts, nil, fmt.Errorf("invalid --mcp-max-ports %q", val)
			}
			opts.MCPMaxPorts = n
		case arg == "--mcp-allow-upload-dir" || strings.HasPrefix(arg, "--mcp-allow-upload-dir="):
			val, nextI, err := readValue(i, "--mcp-allow-upload-dir")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.MCPAllowUploadDir = append(opts.MCPAllowUploadDir, val)
		case arg == "--mcp-download-dir" || strings.HasPrefix(arg, "--mcp-download-dir="):
			val, nextI, err := readValue(i, "--mcp-download-dir")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.MCPDownloadDir = val
		case arg == "--mcp-max-sessions" || strings.HasPrefix(arg, "--mcp-max-sessions="):
			val, nextI, err := readValue(i, "--mcp-max-sessions")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 1 {
				return opts, nil, fmt.Errorf("invalid --mcp-max-sessions %q", val)
			}
			opts.MCPMaxSessions = n
		case arg == "--mcp-max-tabs-per-agent" || strings.HasPrefix(arg, "--mcp-max-tabs-per-agent="):
			val, nextI, err := readValue(i, "--mcp-max-tabs-per-agent")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 1 {
				return opts, nil, fmt.Errorf("invalid --mcp-max-tabs-per-agent %q", val)
			}
			opts.MCPMaxTabsAgent = n
		case arg == "--mcp-max-total-tabs" || strings.HasPrefix(arg, "--mcp-max-total-tabs="):
			val, nextI, err := readValue(i, "--mcp-max-total-tabs")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			n, err := strconv.Atoi(strings.TrimSpace(val))
			if err != nil || n < 1 {
				return opts, nil, fmt.Errorf("invalid --mcp-max-total-tabs %q", val)
			}
			opts.MCPMaxTotalTabs = n
		case arg == "--mcp-agent-id" || strings.HasPrefix(arg, "--mcp-agent-id="):
			val, nextI, err := readValue(i, "--mcp-agent-id")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.MCPAgentID = val
		case arg == "--mcp-session-key" || strings.HasPrefix(arg, "--mcp-session-key="):
			val, nextI, err := readValue(i, "--mcp-session-key")
			if err != nil {
				return opts, nil, err
			}
			i = nextI
			opts.MCPSessionKey = val
		default:
			if strings.HasPrefix(arg, "--proxy-server=") {
				chromeProxy = strings.TrimPrefix(arg, "--proxy-server=")
			}
			if strings.HasPrefix(arg, "--user-data-dir=") {
				opts.UserDataDir = strings.TrimPrefix(arg, "--user-data-dir=")
			}
			chromeArgs = append(chromeArgs, arg)
		}
	}

	if opts.Proxy == "" {
		opts.Proxy = chromeProxy
	}
	return opts, chromeArgs, nil
}

// StripStdioProxyFlags removes --mcp-stdio, --mcp-agent-id, and --mcp-session-key flags
// so a --mcp-stdio launch can auto-start a background browser instance cleanly.
func StripStdioProxyFlags(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--mcp-stdio":
			continue
		case arg == "--mcp-agent-id" || arg == "--mcp-session-key":
			if i+1 < len(args) {
				i++
			}
			continue
		case strings.HasPrefix(arg, "--mcp-agent-id=") || strings.HasPrefix(arg, "--mcp-session-key="):
			continue
		default:
			out = append(out, arg)
		}
	}
	return out
}

// PrepareLaunch resolves environment variables, optional profile generation/GeoIP, and exec target.
func PrepareLaunch(
	ctx context.Context,
	exePath string,
	args []string,
	baseEnv []string,
	ipEndpoints []string,
) (LaunchSpec, error) {
	workDir, _ := os.Getwd()
	args, proj, headed, err := applyProject(args, workDir)
	if err != nil {
		return LaunchSpec{}, err
	}
	opts, chromeArgs, err := ParseFlags(args)
	if err != nil {
		return LaunchSpec{}, err
	}
	opts.Project, opts.Headed = proj, headed
	if chromeArgs, err = withExtensions(chromeArgs, proj); err != nil {
		return LaunchSpec{}, err
	}

	envMap := envToMap(baseEnv)

	chromeBin := strings.TrimSpace(opts.ChromeBin)
	if chromeBin == "" {
		chromeBin = strings.TrimSpace(envMap["ARGENTUM_CHROME_BIN"])
	}
	if chromeBin == "" {
		chromeBin = resolvePlatformChromeBin(exePath, envMap)
	}

	outEnv := make([]string, len(baseEnv))
	copy(outEnv, baseEnv)
	outEnv = applyPlatformEnv(exePath, envMap, outEnv)

	wantsConfig := opts.EnableProfile ||
		opts.HasOS ||
		opts.HasSeed ||
		opts.ConfigSource != "" ||
		opts.EnableGeoIP ||
		envMap["ARGENTUM_AUTO_PROFILE"] == "1"

	var (
		resolvedJSON string
		spoofed      *config.MaskConfig
	)
	if wantsConfig {
		cfg, err := resolveMaskConfig(opts, envMap)
		if err != nil {
			return LaunchSpec{}, err
		}
		if opts.EnableGeoIP {
			dbPath := firstNonEmpty(
				opts.GeoIPDB,
				envMap["ARGENTUM_GEOIP_DB"],
				defaultGeoIPPath(exePath, envMap),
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
		if proj != nil && opts.ConfigSource == "" {
			if err := proj.ApplyTo(&cfg); err != nil {
				return LaunchSpec{}, err
			}
		}
		spoofed = &cfg
		resolvedJSON, err = cfg.MarshalJSONString()
		if err != nil {
			return LaunchSpec{}, fmt.Errorf("marshal ARGENTUM_CONFIG: %w", err)
		}
		outEnv = setEnv(outEnv, "ARGENTUM_CONFIG", resolvedJSON)
	} else {
		resolvedJSON = envMap["ARGENTUM_CONFIG"]
	}

	if proj != nil {
		chromeArgs = withProjectScreen(chromeArgs, proj, spoofed)
	}

	return LaunchSpec{
		ChromeBin:   chromeBin,
		Args:        chromeArgs,
		Env:         outEnv,
		PrintConfig: opts.PrintConfig,
		ConfigJSON:  resolvedJSON,
		Options:     opts,
	}, nil
}

func resolveMaskConfig(opts LauncherOptions, envMap map[string]string) (config.MaskConfig, error) {
	if opts.ConfigSource != "" {
		return loadMaskConfigSource(opts.ConfigSource)
	}
	if !opts.EnableProfile && !opts.HasOS && !opts.HasSeed && envMap["ARGENTUM_CONFIG"] != "" {
		return loadMaskConfigSource(envMap["ARGENTUM_CONFIG"])
	}
	gen := profile.Options{OS: opts.OS, Seed: opts.Seed}
	if opts.Project != nil && opts.Project.Spoof != nil {
		gen.Locale, gen.Timezone = opts.Project.Spoof.Locale, opts.Project.Spoof.Timezone
	}
	return profile.Generate(gen)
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
	sep := string(os.PathListSeparator)
	parts := strings.Split(existing, sep)
	for _, p := range parts {
		if p == entry {
			return existing
		}
	}
	return entry + sep + existing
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
