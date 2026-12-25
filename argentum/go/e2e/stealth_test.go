package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
)

func getRepoRoot(t *testing.T) string {
	t.Helper()
	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Skip("unable to resolve test file path")
	}
	return filepath.Clean(filepath.Join(filepath.Dir(file), "..", "..", ".."))
}

func resolveBrowserBinary(t *testing.T) string {
	t.Helper()
	if bin := os.Getenv("ARGENTUM_BIN"); bin != "" {
		if _, err := os.Stat(bin); err != nil {
			t.Skipf("ARGENTUM_BIN=%q not accessible: %v", bin, err)
		}
		return bin
	}

	outDir := filepath.Join(getRepoRoot(t), "build", "src", "out", "Default")
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			filepath.Join(outDir, "Argentum.app", "Contents", "MacOS", "Argentum"),
			filepath.Join(outDir, "Chromium.app", "Contents", "MacOS", "Chromium"),
			filepath.Join(outDir, "chrome"),
		}
	case "windows":
		candidates = []string{filepath.Join(outDir, "chrome.exe")}
	default:
		candidates = []string{filepath.Join(outDir, "chrome")}
	}
	for _, bin := range candidates {
		if _, err := os.Stat(bin); err == nil {
			return bin
		}
	}
	t.Skipf("built browser binary not found in %s; set ARGENTUM_BIN to run E2E stealth tests", outDir)
	return ""
}

func resolveAppImageBinary(t *testing.T) string {
	t.Helper()
	if runtime.GOOS != "linux" {
		t.Skip("AppImage smoke test is Linux-only")
	}
	if appImg := os.Getenv("ARGENTUM_APPIMAGE"); appImg != "" {
		if _, err := os.Stat(appImg); err != nil {
			t.Skipf("ARGENTUM_APPIMAGE=%q not accessible: %v", appImg, err)
		}
		return appImg
	}

	pattern := filepath.Join(getRepoRoot(t), "build", "dist", "Argentum-*-x86_64.AppImage")
	matches, err := filepath.Glob(pattern)
	if err != nil || len(matches) == 0 {
		t.Skipf("no AppImage found matching %s; set ARGENTUM_APPIMAGE to run AppImage smoke test", pattern)
	}
	sort.Strings(matches)
	return matches[len(matches)-1]
}

func launchBinaryWithArgs(t *testing.T, bin string, env []string, extraArgs []string, enableAutomation bool, timeout time.Duration) *cdp.Browser {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), timeout+15*time.Second)
	defer cancel()

	browser, err := cdp.Launch(ctx, cdp.LaunchOptions{
		BinaryPath:       bin,
		ExtraArgs:        extraArgs,
		Env:              env,
		Headless:         true,
		EnableAutomation: enableAutomation,
		Timeout:          timeout,
	})
	if err != nil {
		t.Fatalf("launch browser (%s): %v", bin, err)
	}
	t.Cleanup(func() {
		_ = browser.Close()
	})
	return browser
}

func launchBinary(t *testing.T, bin string, env []string, enableAutomation bool, timeout time.Duration) *cdp.Browser {
	return launchBinaryWithArgs(t, bin, env, nil, enableAutomation, timeout)
}

func launchWithConfig(t *testing.T, cfg *config.MaskConfig, enableAutomation bool) *cdp.Browser {
	t.Helper()
	bin := resolveBrowserBinary(t)

	var env []string
	if cfg != nil {
		raw, err := cfg.MarshalJSONString()
		if err != nil {
			t.Fatalf("marshal ARGENTUM_CONFIG: %v", err)
		}
		env = append(env, "ARGENTUM_CONFIG="+raw)
	}

	return launchBinary(t, bin, env, enableAutomation, 20*time.Second)
}

func runSuite(t *testing.T, browser *cdp.Browser, pageURL string, enableRuntime bool) detectserver.SuiteReport {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	page, err := browser.NewPage(ctx, enableRuntime)
	if err != nil {
		t.Fatalf("NewPage(enableRuntime=%v): %v", enableRuntime, err)
	}
	if err := page.Navigate(ctx, pageURL); err != nil {
		t.Fatalf("Navigate(%s): %v", pageURL, err)
	}

	raw, err := page.WaitForDetectionResult(ctx, 20*time.Second)
	if err != nil {
		t.Fatalf("WaitForDetectionResult(%s): %v", pageURL, err)
	}

	var report detectserver.SuiteReport
	if err := json.Unmarshal(raw, &report); err != nil {
		t.Fatalf("unmarshal SuiteReport: %v\nraw=%s", err, string(raw))
	}

	for _, c := range report.Checks {
		c := c
		t.Run(c.Name, func(t *testing.T) {
			if c.Passed {
				t.Logf("[PASS] %s (%s)", c.Detail, c.Actual)
				return
			}
			t.Errorf("[FAIL] %s\n  expected: %s\n  actual:   %s", c.Detail, c.Expected, c.Actual)
		})
	}
	return report
}

func identityQueryForProfile(cfg config.MaskConfig) string {
	q := url.Values{}
	q.Set("expected_ua", cfg.Navigator.UserAgent)
	q.Set("expected_platform", cfg.Navigator.Platform)
	q.Set("expected_ch_platform", cfg.ClientHints.Platform)
	q.Set("expected_ch_platform_version", cfg.ClientHints.PlatformVersion)
	q.Set("expected_ch_arch", cfg.ClientHints.Architecture)
	q.Set("expected_ch_bitness", cfg.ClientHints.Bitness)
	q.Set("expected_ch_full_version", cfg.ClientHints.FullVersion)
	q.Set("expected_ch_model", cfg.ClientHints.Model)
	q.Set("expected_ch_mobile", fmt.Sprintf("%v", cfg.ClientHints.Mobile))
	q.Set("expected_lang", cfg.Navigator.Language)
	q.Set("expected_languages", strings.Join(cfg.Navigator.Languages, ","))
	q.Set("expected_cores", fmt.Sprintf("%d", cfg.Navigator.HardwareConcurrency))
	q.Set("expected_memory", fmt.Sprintf("%g", cfg.Navigator.DeviceMemory))
	return q.Encode()
}

func TestStealth_AutomationAndCDP(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg := config.DefaultWindowsTestProfile(133742)
	browser := launchWithConfig(t, &cfg, true)
	runSuite(t, browser, srv.URL+"/sites/automation", true)
}

func TestStealth_ChromeIdentityAndWorkers(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg := config.DefaultWindowsTestProfile(133742)
	browser := launchWithConfig(t, &cfg, false)

	runSuite(t, browser, srv.URL+"/sites/identity?"+identityQueryForProfile(cfg), false)
}

func TestStealth_HardwareAndViewport(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg := config.DefaultWindowsTestProfile(133742)
	browser := launchWithConfig(t, &cfg, false)

	q := url.Values{}
	q.Set("width", fmt.Sprintf("%d", cfg.Screen.Width))
	q.Set("height", fmt.Sprintf("%d", cfg.Screen.Height))
	q.Set("avail_width", fmt.Sprintf("%d", cfg.Screen.AvailWidth))
	q.Set("avail_height", fmt.Sprintf("%d", cfg.Screen.AvailHeight))
	q.Set("color_depth", fmt.Sprintf("%d", cfg.Screen.ColorDepth))
	q.Set("dpr", fmt.Sprintf("%g", cfg.Screen.DevicePixelRatio))
	q.Set("cores", fmt.Sprintf("%d", cfg.Navigator.HardwareConcurrency))
	q.Set("memory", fmt.Sprintf("%g", cfg.Navigator.DeviceMemory))
	q.Set("touch", fmt.Sprintf("%d", cfg.Navigator.MaxTouchPoints))

	runSuite(t, browser, srv.URL+"/sites/hardware?"+q.Encode(), false)
}

func TestStealth_GraphicsCanvasWebGL(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg1 := config.DefaultWindowsTestProfile(133742)
	cfg2 := config.DefaultWindowsTestProfile(999999)

	q := url.Values{}
	q.Set("webgl_vendor", cfg1.WebGL.Vendor)
	q.Set("webgl_renderer", cfg1.WebGL.Renderer)
	q.Set("max_texture_size", fmt.Sprintf("%d", cfg1.WebGL.MaxTextureSize))
	q.Set("max_vertex_attribs", fmt.Sprintf("%d", cfg1.WebGL.MaxVertexAttribs))
	q.Set("webgpu_vendor", cfg1.WebGPU.Vendor)
	q.Set("webgpu_arch", cfg1.WebGPU.Architecture)
	q.Set("webgpu_desc", cfg1.WebGPU.Description)
	targetURL := srv.URL + "/sites/graphics?" + q.Encode()

	var report1, report2 detectserver.SuiteReport
	t.Run("session_1", func(t *testing.T) {
		b1 := launchWithConfig(t, &cfg1, false)
		report1 = runSuite(t, b1, targetURL, false)
	})
	t.Run("session_2", func(t *testing.T) {
		b2 := launchWithConfig(t, &cfg2, false)
		report2 = runSuite(t, b2, targetURL, false)
	})

	t.Run("canvas_cross_session_varies", func(t *testing.T) {
		h1, _ := report1.Meta["canvasHash"].(string)
		h2, _ := report2.Meta["canvasHash"].(string)
		if h1 == "" || h2 == "" {
			t.Fatalf("missing canvasHash in meta: h1=%q h2=%q", h1, h2)
		}
		if h1 == h2 {
			t.Errorf("[FAIL] Canvas hash did not vary across different canvas.seed sessions (%s == %s)", h1, h2)
		}
	})

	t.Run("offscreen_canvas_cross_session_varies", func(t *testing.T) {
		h1, _ := report1.Meta["offscreenCanvasHash"].(string)
		h2, _ := report2.Meta["offscreenCanvasHash"].(string)
		if h1 == "" || h2 == "" {
			t.Fatalf("missing offscreenCanvasHash in meta: h1=%q h2=%q", h1, h2)
		}
		if h1 == h2 {
			t.Errorf("[FAIL] OffscreenCanvas hash did not vary across different canvas.seed sessions (%s == %s)", h1, h2)
		}
	})
}

func TestStealth_AudioMediaFonts(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg1 := config.DefaultWindowsTestProfile(133742)
	cfg2 := config.DefaultWindowsTestProfile(999999)

	q := url.Values{}
	q.Set("sample_rate", fmt.Sprintf("%d", cfg1.Audio.SampleRate))
	q.Set("output_latency", fmt.Sprintf("%g", cfg1.Audio.OutputLatency))
	q.Set("max_channels", fmt.Sprintf("%d", cfg1.Audio.MaxChannelCount))
	q.Set("expect_os", cfg1.Fonts.OS)
	q.Set("expected_devices", fmt.Sprintf("%d", len(cfg1.MediaDevices)))
	q.Set("expected_audio_in_label", cfg1.MediaDevices[0].Label)
	q.Set("expected_video_in_label", cfg1.MediaDevices[2].Label)
	q.Set("expected_voice_name", cfg1.Voices[0].Name)
	q.Set("expected_voice_lang", cfg1.Voices[0].Lang)
	targetURL := srv.URL + "/sites/audio-media?" + q.Encode()

	var report1, report2 detectserver.SuiteReport
	t.Run("session_1", func(t *testing.T) {
		b1 := launchWithConfig(t, &cfg1, false)
		report1 = runSuite(t, b1, targetURL, false)
	})
	t.Run("session_2", func(t *testing.T) {
		b2 := launchWithConfig(t, &cfg2, false)
		report2 = runSuite(t, b2, targetURL, false)
	})

	t.Run("audio_cross_session_varies", func(t *testing.T) {
		h1, _ := report1.Meta["audioHash"].(string)
		h2, _ := report2.Meta["audioHash"].(string)
		if h1 == "" || h2 == "" {
			t.Fatalf("missing audioHash in meta: h1=%q h2=%q", h1, h2)
		}
		if h1 == h2 {
			t.Errorf("[FAIL] Audio hash did not vary across different audio.seed sessions (%s == %s)", h1, h2)
		}
	})
}

func TestStealth_NetworkGeoWebRTC(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg := config.DefaultWindowsTestProfile(133742)
	browser := launchWithConfig(t, &cfg, false)

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := browser.GrantPermissions(ctx, srv.URL, []string{"geolocation"}); err != nil {
		t.Fatalf("GrantPermissions(geolocation): %v", err)
	}

	q := url.Values{}
	q.Set("timezone", cfg.Timezone)
	q.Set("expected_offsets", "240,300")
	q.Set("locale", cfg.Locale)
	q.Set("lat", fmt.Sprintf("%.4f", cfg.Geolocation.Latitude))
	q.Set("lon", fmt.Sprintf("%.4f", cfg.Geolocation.Longitude))
	q.Set("accuracy", fmt.Sprintf("%g", cfg.Geolocation.Accuracy))
	q.Set("webrtc_ipv4", cfg.WebRTC.IPv4)
	q.Set("webrtc_ipv6", cfg.WebRTC.IPv6)

	runSuite(t, browser, srv.URL+"/sites/network-geo?"+q.Encode(), false)
}

func TestStealth_ConfigModes(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	bin := resolveBrowserBinary(t)

	t.Run("file_path_config", func(t *testing.T) {
		cfg := config.DefaultWindowsTestProfile(133742)
		raw, err := cfg.MarshalJSONString()
		if err != nil {
			t.Fatalf("marshal profile: %v", err)
		}
		cfgPath := filepath.Join(t.TempDir(), "profile.json")
		if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
			t.Fatalf("write profile.json: %v", err)
		}
		browser := launchBinary(t, bin, []string{"ARGENTUM_CONFIG=" + cfgPath}, false, 20*time.Second)
		runSuite(t, browser, srv.URL+"/sites/identity?"+identityQueryForProfile(cfg), false)
	})

	t.Run("unset_config_default_parity", func(t *testing.T) {
		browser := launchWithConfig(t, nil, true)
		t.Run("automation", func(t *testing.T) {
			runSuite(t, browser, srv.URL+"/sites/automation", true)
		})
		t.Run("identity_defaults", func(t *testing.T) {
			runSuite(t, browser, srv.URL+"/sites/identity", false)
		})
	})
}

func TestStealth_AppImageSmoke(t *testing.T) {
	appImage := resolveAppImageBinary(t)
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	cfg := config.DefaultWindowsTestProfile(133742)
	raw, err := cfg.MarshalJSONString()
	if err != nil {
		t.Fatalf("marshal profile: %v", err)
	}

	// The extracted AppImage takes 900 MB, and stays behind when the browser is stopped.
	extract := []string{"APPIMAGE_EXTRACT_AND_RUN=1", "TMPDIR=" + t.TempDir()}
	env := append([]string{"ARGENTUM_CONFIG=" + raw}, extract...)
	// Any free port: the AppImage may already be running on the default one.
	browser := launchBinaryWithArgs(t, appImage, env, []string{"--mcp-port=0"}, true, 45*time.Second)

	t.Run("automation", func(t *testing.T) {
		runSuite(t, browser, srv.URL+"/sites/automation", true)
	})
	t.Run("identity", func(t *testing.T) {
		runSuite(t, browser, srv.URL+"/sites/identity?"+identityQueryForProfile(cfg), false)
	})

	t.Run("generated_profile", func(t *testing.T) {
		genCfg, err := profile.Generate(profile.Options{
			OS:   "windows",
			Seed: 133742,
		})
		if err != nil {
			t.Fatalf("profile.Generate: %v", err)
		}
		genBrowser := launchBinaryWithArgs(
			t,
			appImage,
			extract,
			[]string{"--mcp-port=0", "--argentum-profile", "--argentum-os=windows", "--argentum-seed=133742"},
			true,
			45*time.Second,
		)
		t.Run("automation", func(t *testing.T) {
			runSuite(t, genBrowser, srv.URL+"/sites/automation", true)
		})
		t.Run("identity", func(t *testing.T) {
			runSuite(t, genBrowser, srv.URL+"/sites/identity?"+identityQueryForProfile(genCfg), false)
		})
	})
}
