package profile

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"strings"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
)

const DefaultChromeVersion = "159.0.8154.58"

// Options controls deterministic or randomized coherent profile generation.
type Options struct {
	OS            string
	Seed          int64
	ChromeVersion string
	Locale        string
	Timezone      string
}

type gpuPreset struct {
	WebGLVendor      string
	WebGLRenderer    string
	MaxTextureSize   int
	MaxVertexAttribs int
	WebGPUVendor     string
	WebGPUArch       string
	WebGPUDesc       string
}

type screenPreset struct {
	Width       int
	Height      int
	AvailWidth  int
	AvailHeight int
	ColorDepth  int
	DPR         float64
}

type osPreset struct {
	OSName             string
	NavigatorPlatform  string
	CHPlatform         string
	CHPlatformVersions []string
	ARCHChoices        []string
	UATemplate         string
	Screens            []screenPreset
	GPUs               []gpuPreset
	SampleRates        []int
	FontAllowlist      []string
	MediaDevices       []config.MediaDeviceConfig
}

var windowsPreset = osPreset{
	OSName:             "windows",
	NavigatorPlatform:  "Win32",
	CHPlatform:         "Windows",
	CHPlatformVersions: []string{"15.0.0", "14.0.0"},
	ARCHChoices:        []string{"x86"},
	UATemplate:         "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s.0.0.0 Safari/537.36",
	Screens: []screenPreset{
		{Width: 1920, Height: 1080, AvailWidth: 1920, AvailHeight: 1040, ColorDepth: 24, DPR: 1.0},
		{Width: 2560, Height: 1440, AvailWidth: 2560, AvailHeight: 1400, ColorDepth: 24, DPR: 1.0},
		{Width: 1366, Height: 768, AvailWidth: 1366, AvailHeight: 728, ColorDepth: 24, DPR: 1.0},
	},
	GPUs: []gpuPreset{
		{
			WebGLVendor:      "Google Inc. (NVIDIA)",
			WebGLRenderer:    "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "nvidia",
			WebGPUArch:       "ampere",
			WebGPUDesc:       "NVIDIA GeForce RTX 3060",
		},
		{
			WebGLVendor:      "Google Inc. (Intel)",
			WebGLRenderer:    "ANGLE (Intel, Intel(R) Iris(R) Xe Graphics Direct3D11 vs_5_0 ps_5_0, D3D11)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "intel",
			WebGPUArch:       "gen-12lp",
			WebGPUDesc:       "Intel(R) Iris(R) Xe Graphics",
		},
		{
			WebGLVendor:      "Google Inc. (AMD)",
			WebGLRenderer:    "ANGLE (AMD, AMD Radeon RX 6600 Direct3D11 vs_5_0 ps_5_0, D3D11)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "amd",
			WebGPUArch:       "rdna-2",
			WebGPUDesc:       "AMD Radeon RX 6600",
		},
	},
	SampleRates:   []int{44100, 48000},
	FontAllowlist: []string{"Arial", "Calibri", "Consolas", "Segoe UI", "Times New Roman", "Verdana", "Georgia", "Tahoma"},
	MediaDevices: []config.MediaDeviceConfig{
		{Kind: "audioinput", Label: "Microphone (Realtek(R) Audio)", DeviceID: "default", GroupID: "audio-1"},
		{Kind: "audiooutput", Label: "Speakers (Realtek(R) Audio)", DeviceID: "default", GroupID: "audio-1"},
		{Kind: "videoinput", Label: "Integrated Webcam (04f2:b6d0)", DeviceID: "cam-1", GroupID: "video-1"},
	},
}

var macosPreset = osPreset{
	OSName:             "macos",
	NavigatorPlatform:  "MacIntel",
	CHPlatform:         "macOS",
	CHPlatformVersions: []string{"14.5.0", "15.1.0"},
	ARCHChoices:        []string{"arm", "arm", "x86"},
	UATemplate:         "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s.0.0.0 Safari/537.36",
	Screens: []screenPreset{
		{Width: 1440, Height: 900, AvailWidth: 1440, AvailHeight: 875, ColorDepth: 24, DPR: 2.0},
		{Width: 1512, Height: 982, AvailWidth: 1512, AvailHeight: 944, ColorDepth: 24, DPR: 2.0},
		{Width: 1920, Height: 1080, AvailWidth: 1920, AvailHeight: 1055, ColorDepth: 24, DPR: 1.0},
	},
	GPUs: []gpuPreset{
		{
			WebGLVendor:      "Google Inc. (Apple)",
			WebGLRenderer:    "ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "apple",
			WebGPUArch:       "metal-3",
			WebGPUDesc:       "Apple M2",
		},
		{
			WebGLVendor:      "Google Inc. (Apple)",
			WebGLRenderer:    "ANGLE (Apple, ANGLE Metal Renderer: Apple M3, Unspecified Version)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "apple",
			WebGPUArch:       "metal-3",
			WebGPUDesc:       "Apple M3",
		},
		{
			WebGLVendor:      "Google Inc. (Intel)",
			WebGLRenderer:    "ANGLE (Intel Inc., Intel(R) Iris(TM) Plus Graphics, OpenGL 4.1)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "intel",
			WebGPUArch:       "gen-11",
			WebGPUDesc:       "Intel Iris Plus Graphics",
		},
	},
	SampleRates:   []int{44100, 48000},
	FontAllowlist: []string{"Arial", "Helvetica", "Helvetica Neue", "Times", "Times New Roman", "Courier", "Georgia", "Verdana"},
	MediaDevices: []config.MediaDeviceConfig{
		{Kind: "audioinput", Label: "MacBook Pro Microphone", DeviceID: "default", GroupID: "audio-1"},
		{Kind: "audiooutput", Label: "MacBook Pro Speakers", DeviceID: "default", GroupID: "audio-1"},
		{Kind: "videoinput", Label: "FaceTime HD Camera", DeviceID: "cam-1", GroupID: "video-1"},
	},
}

var linuxPreset = osPreset{
	OSName:             "linux",
	NavigatorPlatform:  "Linux x86_64",
	CHPlatform:         "Linux",
	CHPlatformVersions: []string{"6.8.0", "6.11.0"},
	ARCHChoices:        []string{"x86"},
	UATemplate:         "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s.0.0.0 Safari/537.36",
	Screens: []screenPreset{
		{Width: 1920, Height: 1080, AvailWidth: 1920, AvailHeight: 1048, ColorDepth: 24, DPR: 1.0},
		{Width: 2560, Height: 1440, AvailWidth: 2560, AvailHeight: 1408, ColorDepth: 24, DPR: 1.0},
		{Width: 1680, Height: 1050, AvailWidth: 1680, AvailHeight: 1018, ColorDepth: 24, DPR: 1.0},
	},
	GPUs: []gpuPreset{
		{
			WebGLVendor:      "Google Inc. (NVIDIA)",
			WebGLRenderer:    "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060/PCIe/SSE2, OpenGL 4.5.0 NVIDIA 550.90)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "nvidia",
			WebGPUArch:       "ampere",
			WebGPUDesc:       "NVIDIA GeForce RTX 3060",
		},
		{
			WebGLVendor:      "Google Inc. (AMD)",
			WebGLRenderer:    "ANGLE (AMD, AMD Radeon RX 6600 (radeonsi navi23 LLVM 17.0.6), OpenGL 4.6)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "amd",
			WebGPUArch:       "rdna-2",
			WebGPUDesc:       "AMD Radeon RX 6600",
		},
		{
			WebGLVendor:      "Google Inc. (Intel)",
			WebGLRenderer:    "ANGLE (Intel, Mesa Intel(R) UHD Graphics 630 (CFL GT2), OpenGL 4.6)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
			WebGPUVendor:     "intel",
			WebGPUArch:       "gen-9",
			WebGPUDesc:       "Mesa Intel(R) UHD Graphics 630",
		},
	},
	SampleRates:   []int{48000, 44100},
	FontAllowlist: []string{"DejaVu Sans", "Liberation Sans", "Liberation Serif", "Noto Sans", "Arial", "Times New Roman"},
	MediaDevices: []config.MediaDeviceConfig{
		{Kind: "audioinput", Label: "Built-in Audio Analog Stereo", DeviceID: "default", GroupID: "audio-1"},
		{Kind: "audiooutput", Label: "Built-in Audio Analog Stereo", DeviceID: "default", GroupID: "audio-1"},
		{Kind: "videoinput", Label: "HD Webcam (046d:0825)", DeviceID: "cam-1", GroupID: "video-1"},
	},
}

var osPresets = map[string]osPreset{
	"windows": windowsPreset,
	"macos":   macosPreset,
	"linux":   linuxPreset,
}

var coreChoices = []int{4, 8, 12, 16}
var memoryChoices = []float64{8, 16}

type splitMix64 struct {
	state uint64
}

func (s *splitMix64) next() uint64 {
	s.state += 0x9E3779B97F4A7C15
	z := s.state
	z = (z ^ (z >> 30)) * 0xBF58476D1CE4E5B9
	z = (z ^ (z >> 27)) * 0x94D049BB133111EB
	return z ^ (z >> 31)
}

func (s *splitMix64) pick(n int) int {
	if n <= 1 {
		return 0
	}
	return int(s.next() % uint64(n))
}

func randomPositiveSeed() (int64, error) {
	var buf [8]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return 0, fmt.Errorf("read crypto/rand: %w", err)
	}
	v := int64(binary.LittleEndian.Uint64(buf[:]) & 0x7fffffffffffffff)
	if v == 0 {
		v = 133742
	}
	return v, nil
}

// NormalizeLocale returns a canonical BCP-47 tag (e.g., "pt_BR" -> "pt-BR").
func NormalizeLocale(locale string) string {
	s := strings.TrimSpace(strings.ReplaceAll(locale, "_", "-"))
	if s == "" {
		return "en-US"
	}
	parts := strings.Split(s, "-")
	for i, p := range parts {
		if i == 0 {
			parts[i] = strings.ToLower(p)
		} else if len(p) == 2 {
			parts[i] = strings.ToUpper(p)
		}
	}
	return strings.Join(parts, "-")
}

// LanguagesForLocale derives an ordered navigator.languages list matching Chrome conventions.
func LanguagesForLocale(locale string) []string {
	loc := NormalizeLocale(locale)
	base := loc
	if idx := strings.IndexByte(loc, '-'); idx > 0 {
		base = loc[:idx]
	}

	out := []string{loc}
	if base != "" && !strings.EqualFold(base, loc) {
		out = append(out, strings.ToLower(base))
	}
	if !strings.EqualFold(base, "en") {
		out = append(out, "en-US", "en")
	} else if !strings.EqualFold(loc, "en-US") {
		out = append(out, "en-US")
	}
	return out
}

func voicesForOSAndLocale(osName, locale string) []config.VoiceConfig {
	loc := NormalizeLocale(locale)
	lower := strings.ToLower(loc)

	switch osName {
	case "windows":
		switch lower {
		case "pt-br":
			return []config.VoiceConfig{
				{Name: "Microsoft Maria - Portuguese (Brazil)", Lang: "pt-BR", LocalService: true, Default: true},
				{Name: "Microsoft Daniel - Portuguese (Brazil)", Lang: "pt-BR", LocalService: true, Default: false},
			}
		case "de-de":
			return []config.VoiceConfig{
				{Name: "Microsoft Hedda - German (Germany)", Lang: "de-DE", LocalService: true, Default: true},
				{Name: "Microsoft Katja - German (Germany)", Lang: "de-DE", LocalService: true, Default: false},
			}
		case "fr-fr":
			return []config.VoiceConfig{
				{Name: "Microsoft Hortense - French (France)", Lang: "fr-FR", LocalService: true, Default: true},
			}
		case "es-es", "es-mx":
			return []config.VoiceConfig{
				{Name: "Microsoft Helena - Spanish (Spain)", Lang: loc, LocalService: true, Default: true},
			}
		case "ja-jp":
			return []config.VoiceConfig{
				{Name: "Microsoft Haruka - Japanese (Japan)", Lang: "ja-JP", LocalService: true, Default: true},
			}
		default:
			if strings.HasPrefix(lower, "en-") && lower != "en-us" {
				return []config.VoiceConfig{
					{Name: "Microsoft Hazel - English (Great Britain)", Lang: loc, LocalService: true, Default: true},
					{Name: "Microsoft David - English (United States)", Lang: "en-US", LocalService: true, Default: false},
				}
			}
			return []config.VoiceConfig{
				{Name: "Microsoft David - English (United States)", Lang: "en-US", LocalService: true, Default: true},
				{Name: "Microsoft Zira - English (United States)", Lang: "en-US", LocalService: true, Default: false},
			}
		}
	case "macos":
		switch lower {
		case "pt-br":
			return []config.VoiceConfig{
				{Name: "Luciana", Lang: "pt-BR", LocalService: true, Default: true},
				{Name: "Samantha", Lang: "en-US", LocalService: true, Default: false},
			}
		case "de-de":
			return []config.VoiceConfig{
				{Name: "Anna", Lang: "de-DE", LocalService: true, Default: true},
				{Name: "Samantha", Lang: "en-US", LocalService: true, Default: false},
			}
		default:
			return []config.VoiceConfig{
				{Name: "Samantha", Lang: loc, LocalService: true, Default: true},
				{Name: "Alex", Lang: "en-US", LocalService: true, Default: false},
			}
		}
	default:
		switch lower {
		case "pt-br":
			return []config.VoiceConfig{
				{Name: "Portuguese (Brazil)", Lang: "pt-BR", LocalService: true, Default: true},
			}
		case "de-de":
			return []config.VoiceConfig{
				{Name: "German", Lang: "de-DE", LocalService: true, Default: true},
			}
		default:
			return []config.VoiceConfig{
				{Name: "English (America)", Lang: loc, LocalService: true, Default: true},
			}
		}
	}
}

// Generate synthesizes a coherent MaskConfig aligned to Chrome desktop presets.
func Generate(opts Options) (config.MaskConfig, error) {
	seed := opts.Seed
	if seed == 0 {
		var err error
		seed, err = randomPositiveSeed()
		if err != nil {
			return config.MaskConfig{}, err
		}
	}
	rng := &splitMix64{state: uint64(seed)}

	osName := strings.ToLower(strings.TrimSpace(opts.OS))
	if osName == "" {
		choices := []string{"windows", "macos", "linux"}
		osName = choices[rng.pick(len(choices))]
	}
	preset, ok := osPresets[osName]
	if !ok {
		return config.MaskConfig{}, fmt.Errorf("unsupported target OS %q (expected windows, macos, or linux)", opts.OS)
	}

	chromeVer := strings.TrimSpace(opts.ChromeVersion)
	if chromeVer == "" {
		chromeVer = DefaultChromeVersion
	}
	major := chromeVer
	if idx := strings.IndexByte(chromeVer, '.'); idx > 0 {
		major = chromeVer[:idx]
	}

	locale := NormalizeLocale(opts.Locale)
	languages := LanguagesForLocale(locale)
	tz := strings.TrimSpace(opts.Timezone)
	if tz == "" {
		tz = "America/New_York"
	}

	scr := preset.Screens[rng.pick(len(preset.Screens))]
	gpuIdx := rng.pick(len(preset.GPUs))
	gpu := preset.GPUs[gpuIdx]
	arch := preset.ARCHChoices[gpuIdx%len(preset.ARCHChoices)]
	platVer := preset.CHPlatformVersions[rng.pick(len(preset.CHPlatformVersions))]
	cores := coreChoices[rng.pick(len(coreChoices))]
	mem := memoryChoices[rng.pick(len(memoryChoices))]
	sampleRate := preset.SampleRates[rng.pick(len(preset.SampleRates))]

	fonts := make([]string, len(preset.FontAllowlist))
	copy(fonts, preset.FontAllowlist)
	devs := make([]config.MediaDeviceConfig, len(preset.MediaDevices))
	copy(devs, preset.MediaDevices)

	return config.MaskConfig{
		Seed: seed,
		Navigator: config.NavigatorConfig{
			UserAgent:           fmt.Sprintf(preset.UATemplate, major),
			Platform:            preset.NavigatorPlatform,
			Language:            locale,
			Languages:           languages,
			HardwareConcurrency: cores,
			DeviceMemory:        mem,
			MaxTouchPoints:      0,
		},
		ClientHints: config.ClientHintsConfig{
			Brands: []config.BrandVersion{
				{Brand: "Chromium", Version: major},
				{Brand: "Google Chrome", Version: major},
				{Brand: "Not_A Brand", Version: "24"},
			},
			FullVersion:     chromeVer,
			Platform:        preset.CHPlatform,
			PlatformVersion: platVer,
			Architecture:    arch,
			Bitness:         "64",
			Model:           "",
			Mobile:          false,
		},
		Screen: config.ScreenConfig{
			Width:            scr.Width,
			Height:           scr.Height,
			AvailWidth:       scr.AvailWidth,
			AvailHeight:      scr.AvailHeight,
			ColorDepth:       scr.ColorDepth,
			DevicePixelRatio: scr.DPR,
		},
		WebGL: config.WebGLConfig{
			Vendor:           gpu.WebGLVendor,
			Renderer:         gpu.WebGLRenderer,
			MaxTextureSize:   gpu.MaxTextureSize,
			MaxVertexAttribs: gpu.MaxVertexAttribs,
		},
		WebGPU: config.WebGPUConfig{
			Vendor:       gpu.WebGPUVendor,
			Architecture: gpu.WebGPUArch,
			Description:  gpu.WebGPUDesc,
		},
		Audio: config.AudioConfig{
			SampleRate:      sampleRate,
			OutputLatency:   0.01,
			MaxChannelCount: 2,
			Seed:            seed,
		},
		Canvas: config.CanvasConfig{
			Seed: seed,
		},
		Fonts: config.FontsConfig{
			OS:        preset.OSName,
			Allowlist: fonts,
		},
		MediaDevices: devs,
		Voices:       voicesForOSAndLocale(preset.OSName, locale),
		Timezone:     tz,
		Locale:       locale,
	}, nil
}

// Validate checks internal cross-surface consistency of a MaskConfig profile.
func Validate(cfg config.MaskConfig) error {
	ua := cfg.Navigator.UserAgent
	if ua == "" {
		return errors.New("navigator.userAgent must not be empty")
	}
	if strings.Contains(ua, "HeadlessChrome") || strings.Contains(ua, "Argentum") {
		return fmt.Errorf("navigator.userAgent contains automation/fork token: %q", ua)
	}

	switch cfg.Navigator.Platform {
	case "Win32":
		if cfg.ClientHints.Platform != "Windows" || !strings.Contains(ua, "Windows NT") {
			return fmt.Errorf("Win32 mismatch: ch.platform=%q ua=%q", cfg.ClientHints.Platform, ua)
		}
		if cfg.Fonts.OS != "" && cfg.Fonts.OS != "windows" {
			return fmt.Errorf("Win32 fonts.os mismatch: %q", cfg.Fonts.OS)
		}
	case "MacIntel":
		if cfg.ClientHints.Platform != "macOS" || !strings.Contains(ua, "Macintosh") {
			return fmt.Errorf("MacIntel mismatch: ch.platform=%q ua=%q", cfg.ClientHints.Platform, ua)
		}
		if cfg.Fonts.OS != "" && cfg.Fonts.OS != "macos" {
			return fmt.Errorf("MacIntel fonts.os mismatch: %q", cfg.Fonts.OS)
		}
	case "Linux x86_64":
		if cfg.ClientHints.Platform != "Linux" || !strings.Contains(ua, "X11; Linux") {
			return fmt.Errorf("Linux mismatch: ch.platform=%q ua=%q", cfg.ClientHints.Platform, ua)
		}
		if cfg.Fonts.OS != "" && cfg.Fonts.OS != "linux" {
			return fmt.Errorf("Linux fonts.os mismatch: %q", cfg.Fonts.OS)
		}
	default:
		return fmt.Errorf("unsupported navigator.platform %q", cfg.Navigator.Platform)
	}

	hasChromeBrand := false
	for _, b := range cfg.ClientHints.Brands {
		if strings.Contains(strings.ToLower(b.Brand), "argentum") {
			return fmt.Errorf("forbidden brand %q in clientHints.brands", b.Brand)
		}
		if b.Brand == "Google Chrome" && b.Version != "" {
			hasChromeBrand = true
		}
	}
	if !hasChromeBrand {
		return errors.New("clientHints.brands missing Google Chrome entry")
	}

	if cfg.Navigator.Language == "" || len(cfg.Navigator.Languages) == 0 {
		return errors.New("navigator.language and navigator.languages must be populated")
	}
	if !strings.EqualFold(cfg.Navigator.Language, cfg.Navigator.Languages[0]) {
		return fmt.Errorf("navigator.language %q != navigator.languages[0] %q", cfg.Navigator.Language, cfg.Navigator.Languages[0])
	}
	if cfg.Locale != "" && !strings.EqualFold(cfg.Locale, cfg.Navigator.Language) {
		return fmt.Errorf("locale %q != navigator.language %q", cfg.Locale, cfg.Navigator.Language)
	}

	if cfg.Screen.Width <= 0 || cfg.Screen.Height <= 0 ||
		cfg.Screen.AvailWidth <= 0 || cfg.Screen.AvailHeight <= 0 ||
		cfg.Screen.AvailWidth > cfg.Screen.Width || cfg.Screen.AvailHeight > cfg.Screen.Height ||
		cfg.Screen.ColorDepth < 24 || cfg.Screen.DevicePixelRatio <= 0 || math.IsNaN(cfg.Screen.DevicePixelRatio) {
		return fmt.Errorf("invalid screen geometry: %+v", cfg.Screen)
	}

	lowerGL := strings.ToLower(cfg.WebGL.Vendor + " " + cfg.WebGL.Renderer)
	if cfg.WebGL.Vendor == "" || cfg.WebGL.Renderer == "" {
		return errors.New("webgl vendor/renderer must not be empty")
	}
	if strings.Contains(lowerGL, "swiftshader") || strings.Contains(lowerGL, "llvmpipe") {
		return fmt.Errorf("webgl exposes software renderer: %q", cfg.WebGL.Renderer)
	}
	if cfg.WebGPU.Vendor != "" && !strings.Contains(strings.ToLower(cfg.WebGL.Vendor), strings.ToLower(cfg.WebGPU.Vendor)) {
		return fmt.Errorf("webgl vendor %q incompatible with webgpu vendor %q", cfg.WebGL.Vendor, cfg.WebGPU.Vendor)
	}

	if cfg.Audio.SampleRate <= 0 || cfg.Audio.MaxChannelCount <= 0 {
		return fmt.Errorf("invalid audio config: %+v", cfg.Audio)
	}

	if len(cfg.Fonts.Allowlist) == 0 {
		return errors.New("fonts.allowlist must not be empty")
	}
	if cfg.Fonts.OS != "" && cfg.Fonts.OS != "linux" {
		linuxOnly := map[string]bool{
			"dejavu sans": true, "liberation sans": true, "cantarell": true, "ubuntu": true, "noto sans": true,
		}
		for _, f := range cfg.Fonts.Allowlist {
			if linuxOnly[strings.ToLower(f)] {
				return fmt.Errorf("non-linux profile (%s) contains Linux-specific font %q", cfg.Fonts.OS, f)
			}
		}
	}

	kinds := map[string]bool{}
	for _, d := range cfg.MediaDevices {
		if d.Label == "" {
			return fmt.Errorf("mediaDevice %q has empty label", d.Kind)
		}
		kinds[d.Kind] = true
	}
	if !kinds["audioinput"] || !kinds["audiooutput"] || !kinds["videoinput"] {
		return fmt.Errorf("mediaDevices missing required kinds: %+v", cfg.MediaDevices)
	}

	if len(cfg.Voices) == 0 {
		return errors.New("voices must not be empty")
	}
	hasDefaultVoice := false
	for _, v := range cfg.Voices {
		if v.Name == "" || v.Lang == "" {
			return fmt.Errorf("voice missing name/lang: %+v", v)
		}
		if v.Default {
			hasDefaultVoice = true
		}
	}
	if !hasDefaultVoice {
		return errors.New("voices must have at least one default voice")
	}

	return nil
}

