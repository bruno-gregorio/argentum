package config

import "encoding/json"

// MaskConfig is the top-level JSON schema passed via ARGENTUM_CONFIG.
type MaskConfig struct {
	Seed         int64               `json:"seed"`
	Navigator    NavigatorConfig     `json:"navigator"`
	ClientHints  ClientHintsConfig   `json:"clientHints"`
	Screen       ScreenConfig        `json:"screen"`
	WebGL        WebGLConfig         `json:"webgl"`
	WebGPU       WebGPUConfig        `json:"webgpu"`
	Audio        AudioConfig         `json:"audio"`
	Canvas       CanvasConfig        `json:"canvas"`
	Fonts        FontsConfig         `json:"fonts"`
	MediaDevices []MediaDeviceConfig `json:"mediaDevices,omitempty"`
	Voices       []VoiceConfig       `json:"voices,omitempty"`
	Timezone     string              `json:"timezone"`
	Locale       string              `json:"locale"`
	Geolocation  GeolocationConfig   `json:"geolocation"`
	WebRTC       WebRTCConfig        `json:"webrtc"`
}

// NavigatorConfig defines navigator.* and worker navigator overrides.
type NavigatorConfig struct {
	UserAgent           string   `json:"userAgent"`
	Platform            string   `json:"platform"`
	Language            string   `json:"language"`
	Languages           []string `json:"languages"`
	HardwareConcurrency int      `json:"hardwareConcurrency"`
	DeviceMemory        float64  `json:"deviceMemory"`
	MaxTouchPoints      int      `json:"maxTouchPoints"`
}

// BrandVersion represents an entry in navigator.userAgentData.brands / Sec-CH-UA.
type BrandVersion struct {
	Brand   string `json:"brand"`
	Version string `json:"version"`
}

// ClientHintsConfig defines Sec-CH-UA* headers and navigator.userAgentData overrides.
type ClientHintsConfig struct {
	Brands          []BrandVersion `json:"brands"`
	FullVersion     string         `json:"fullVersion"`
	Platform        string         `json:"platform"`
	PlatformVersion string         `json:"platformVersion"`
	Architecture    string         `json:"architecture"`
	Bitness         string         `json:"bitness"`
	Model           string         `json:"model"`
	Mobile          bool           `json:"mobile"`
}

// ScreenConfig defines screen.*, viewport, and devicePixelRatio overrides.
type ScreenConfig struct {
	Width            int     `json:"width"`
	Height           int     `json:"height"`
	AvailWidth       int     `json:"availWidth"`
	AvailHeight      int     `json:"availHeight"`
	ColorDepth       int     `json:"colorDepth"`
	DevicePixelRatio float64 `json:"devicePixelRatio"`
}

// WebGLConfig defines WebGL1/2 vendor, renderer, and limit overrides.
type WebGLConfig struct {
	Vendor           string `json:"vendor"`
	Renderer         string `json:"renderer"`
	MaxTextureSize   int    `json:"maxTextureSize"`
	MaxVertexAttribs int    `json:"maxVertexAttribs"`
}

// WebGPUConfig defines WebGPU GPUAdapterInfo overrides.
type WebGPUConfig struct {
	Vendor       string `json:"vendor"`
	Architecture string `json:"architecture"`
	Description  string `json:"description"`
}

// AudioConfig defines AudioContext metrics and deterministic audio noise seed.
type AudioConfig struct {
	SampleRate      int     `json:"sampleRate"`
	OutputLatency   float64 `json:"outputLatency"`
	MaxChannelCount int     `json:"maxChannelCount"`
	Seed            int64   `json:"seed"`
}

// CanvasConfig defines deterministic canvas rendering perturbation seed.
type CanvasConfig struct {
	Seed int64 `json:"seed"`
}

// FontsConfig defines OS-matched font allowlisting.
type FontsConfig struct {
	OS        string   `json:"os"`
	Allowlist []string `json:"allowlist"`
}

// MediaDeviceConfig defines a spoofed MediaDeviceInfo item.
type MediaDeviceConfig struct {
	Kind     string `json:"kind"`
	Label    string `json:"label"`
	DeviceID string `json:"deviceId"`
	GroupID  string `json:"groupId"`
}

// VoiceConfig defines a spoofed SpeechSynthesisVoice entry.
type VoiceConfig struct {
	Name         string `json:"name"`
	Lang         string `json:"lang"`
	LocalService bool   `json:"localService"`
	Default      bool   `json:"default"`
}

// GeolocationConfig defines Geolocation API coordinates and accuracy.
type GeolocationConfig struct {
	Latitude  float64 `json:"latitude"`
	Longitude float64 `json:"longitude"`
	Accuracy  float64 `json:"accuracy"`
}

// WebRTCConfig defines spoofed ICE/SDP IP addresses.
type WebRTCConfig struct {
	IPv4 string `json:"ipv4"`
	IPv6 string `json:"ipv6"`
}

// DefaultWindowsTestProfile returns a coherent Windows 11 / Chrome 159 / NVIDIA RTX 3060
// profile in America/New_York (en-US) for E2E verification.
func DefaultWindowsTestProfile(seed int64) MaskConfig {
	return MaskConfig{
		Seed: seed,
		Navigator: NavigatorConfig{
			UserAgent:           "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36",
			Platform:            "Win32",
			Language:            "en-US",
			Languages:           []string{"en-US", "en"},
			HardwareConcurrency: 8,
			DeviceMemory:        8,
			MaxTouchPoints:      0,
		},
		ClientHints: ClientHintsConfig{
			Brands: []BrandVersion{
				{Brand: "Chromium", Version: "159"},
				{Brand: "Google Chrome", Version: "159"},
				{Brand: "Not_A Brand", Version: "24"},
			},
			FullVersion:     "159.0.8154.58",
			Platform:        "Windows",
			PlatformVersion: "15.0.0",
			Architecture:    "x86",
			Bitness:         "64",
			Model:           "",
			Mobile:          false,
		},
		Screen: ScreenConfig{
			Width:            1920,
			Height:           1080,
			AvailWidth:       1920,
			AvailHeight:      1040,
			ColorDepth:       24,
			DevicePixelRatio: 1.0,
		},
		WebGL: WebGLConfig{
			Vendor:           "Google Inc. (NVIDIA)",
			Renderer:         "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)",
			MaxTextureSize:   16384,
			MaxVertexAttribs: 16,
		},
		WebGPU: WebGPUConfig{
			Vendor:       "nvidia",
			Architecture: "ampere",
			Description:  "NVIDIA GeForce RTX 3060",
		},
		Audio: AudioConfig{
			SampleRate:      44100,
			OutputLatency:   0.01,
			MaxChannelCount: 2,
			Seed:            seed,
		},
		Canvas: CanvasConfig{
			Seed: seed,
		},
		Fonts: FontsConfig{
			OS:        "windows",
			Allowlist: []string{"Arial", "Calibri", "Consolas", "Segoe UI", "Times New Roman"},
		},
		MediaDevices: []MediaDeviceConfig{
			{Kind: "audioinput", Label: "Microphone (Realtek(R) Audio)", DeviceID: "default", GroupID: "audio-1"},
			{Kind: "audiooutput", Label: "Speakers (Realtek(R) Audio)", DeviceID: "default", GroupID: "audio-1"},
			{Kind: "videoinput", Label: "Integrated Webcam (04f2:b6d0)", DeviceID: "cam-1", GroupID: "video-1"},
		},
		Voices: []VoiceConfig{
			{Name: "Microsoft David - English (United States)", Lang: "en-US", LocalService: true, Default: true},
			{Name: "Microsoft Zira - English (United States)", Lang: "en-US", LocalService: true, Default: false},
		},
		Timezone: "America/New_York",
		Locale:   "en-US",
		Geolocation: GeolocationConfig{
			Latitude:  40.7128,
			Longitude: -74.006,
			Accuracy:  25.0,
		},
		WebRTC: WebRTCConfig{
			IPv4: "198.51.100.42",
			IPv6: "2001:db8:85a3::8a2e:370:7334",
		},
	}
}

// MarshalJSONString serializes MaskConfig to compact JSON for ARGENTUM_CONFIG.
func (c MaskConfig) MarshalJSONString() (string, error) {
	b, err := json.Marshal(c)
	if err != nil {
		return "", err
	}
	return string(b), nil
}

