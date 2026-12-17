// Package project loads a project's argentum.json or argentum.yaml: the settings otherwise given as
// launcher flags, and a name that gives the project its own logins.
package project

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"

	"go.yaml.in/yaml/v3"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
)

// Config is the content of an argentum.json or argentum.yaml file.
type Config struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	UserDataDir string   `json:"userDataDir"`
	Headless    bool     `json:"headless"`
	Screen      *Screen  `json:"screen"`
	Window      *Window  `json:"window"`
	Proxy       string   `json:"proxy"`
	StartURLs   []string `json:"startUrls"`
	Spoof       *Spoof   `json:"spoof"`
	MCP         MCP      `json:"mcp"`
	Flags       []string `json:"flags"`
	// Extensions turns extensions from the user's extensions file on or off for this project.
	Extensions map[string]bool `json:"extensions,omitempty"`

	// LoadExtensions are the folders of the extensions to load, after Extensions is applied.
	LoadExtensions []string `json:"-"`
	// Path is the file this came from.
	Path string `json:"-"`
	// Discovered is true when the file was found in the working directory rather than asked for.
	Discovered bool `json:"-"`
}

// Screen is the simulated monitor. Width and Height are what pages see in screen.width and
// screen.height; Scale is their devicePixelRatio.
type Screen struct {
	Width  int     `json:"width"`
	Height int     `json:"height"`
	Scale  float64 `json:"scale"`
}

// Window is the initial browser window size.
type Window struct {
	Width  int `json:"width"`
	Height int `json:"height"`
}

// Spoof describes the computer that websites see.
type Spoof struct {
	OS            string          `json:"os"`
	Seed          int64           `json:"seed"`
	Locale        string          `json:"locale"`
	Timezone      string          `json:"timezone"`
	GeoIP         bool            `json:"geoip"`
	GeoIPDatabase string          `json:"geoipDatabase"`
	Overrides     json.RawMessage `json:"overrides"`
}

// MCP configures the bundled MCP server.
type MCP struct {
	Enabled         *bool    `json:"enabled"`
	Port            int      `json:"port"`
	Isolated        bool     `json:"isolated"`
	AllowUploadDirs []string `json:"allowUploadDirs"`
	DownloadDir     string   `json:"downloadDir"`
	MaxSessions     int      `json:"maxSessions"`
	MaxTabsPerAgent int      `json:"maxTabsPerAgent"`
	MaxTotalTabs    int      `json:"maxTotalTabs"`
	DOMOnDisk       bool     `json:"domOnDisk,omitempty"`
}

var validName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// launcherOwned are switches that would contradict the file if passed through "flags".
var launcherOwned = []string{"user-data-dir", "config", "headed", "new-instance", "mcp-stdio"}

// Parse reads a config file. Unknown settings are errors, so typos are not silently ignored.
func Parse(path string) (*Config, error) {
	data, err := readAsJSON(path)
	if err != nil {
		return nil, err
	}
	c := &Config{Path: path}
	if err := strictDecode(data, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if err := c.resolve(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func readAsJSON(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return data, nil
	}
	var doc any
	if err := yaml.Unmarshal(data, &doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if data, err = json.Marshal(doc); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return data, nil
}

func strictDecode(data []byte, into any) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(into); err != nil {
		return errors.New(strings.TrimPrefix(err.Error(), "json: "))
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("unexpected content after the settings")
	}
	return nil
}

func (c *Config) resolve() error {
	if !validName.MatchString(c.Name) {
		return fmt.Errorf("name %q must be lowercase letters, digits, - or _, starting with a letter or digit", c.Name)
	}
	if s := c.Screen; s != nil {
		if s.Width <= 0 || s.Height <= 0 {
			return errors.New("screen needs a positive width and height")
		}
		if s.Scale == 0 {
			s.Scale = 1
		}
		if s.Scale < 0.5 {
			return errors.New("screen.scale must be at least 0.5")
		}
	}
	if w := c.Window; w != nil && (w.Width <= 0 || w.Height <= 0) {
		return errors.New("window needs a positive width and height")
	}
	for _, u := range c.StartURLs {
		if u == "" || strings.HasPrefix(u, "-") {
			return fmt.Errorf("startUrls: %q is not a URL", u)
		}
	}
	for _, f := range c.Flags {
		name, _, _ := strings.Cut(strings.TrimLeft(f, "-"), "=")
		if !strings.HasPrefix(f, "--") || name == "" {
			return fmt.Errorf("flags: %q must start with -- and be one complete flag", f)
		}
		for _, owned := range launcherOwned {
			if name == owned {
				return fmt.Errorf("flags: --%s cannot be set here", name)
			}
		}
	}
	m := c.MCP
	if m.Port < 0 || m.Port > 65535 {
		return fmt.Errorf("mcp.port %d is not a port", m.Port)
	}
	if m.MaxSessions < 0 || m.MaxTabsPerAgent < 0 || m.MaxTotalTabs < 0 {
		return errors.New("mcp limits cannot be negative")
	}
	if s := c.Spoof; s != nil {
		if err := c.resolveSpoof(s); err != nil {
			return err
		}
	}

	if c.UserDataDir == "" {
		dir, err := Dir()
		if err != nil {
			return err
		}
		c.UserDataDir = filepath.Join(dir, c.Name)
	}
	paths := []*string{&c.UserDataDir, &c.MCP.DownloadDir}
	for i := range c.MCP.AllowUploadDirs {
		paths = append(paths, &c.MCP.AllowUploadDirs[i])
	}
	if c.Spoof != nil {
		paths = append(paths, &c.Spoof.GeoIPDatabase)
	}
	for _, path := range paths {
		expanded, err := expandPath(filepath.Dir(c.Path), *path)
		if err != nil {
			return err
		}
		*path = expanded
	}
	var err error
	if c.LoadExtensions, err = EnabledExtensions(c.Extensions); err != nil {
		return err
	}
	if c.Spoof != nil && c.Spoof.Seed == 0 {
		// The same logins should keep coming from the same computer.
		h := fnv.New64a()
		_, _ = h.Write([]byte(c.UserDataDir))
		c.Spoof.Seed = int64(h.Sum64()>>1) | 1
	}
	return nil
}

func (c *Config) resolveSpoof(s *Spoof) error {
	if s.Seed < 0 {
		return errors.New("spoof.seed cannot be negative")
	}
	s.OS = strings.ToLower(strings.TrimSpace(s.OS))
	switch s.OS {
	case "":
		s.OS = map[string]string{"windows": "windows", "darwin": "macos"}[runtime.GOOS]
		if s.OS == "" {
			s.OS = "linux"
		}
	case "windows", "macos", "linux":
	default:
		return fmt.Errorf("spoof.os %q must be windows, macos, or linux", s.OS)
	}
	if s.GeoIP && (s.Locale != "" || s.Timezone != "") {
		return errors.New("spoof.geoip already picks the locale and timezone; remove one or the other")
	}
	return s.applyOverrides(&config.MaskConfig{})
}

// expandPath makes a path absolute: "~" is the home directory, and relative paths start at base.
func expandPath(base, path string) (string, error) {
	if path == "" {
		return "", nil
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		path = filepath.Join(home, strings.TrimPrefix(path, "~"))
	}
	if !filepath.IsAbs(path) {
		path = filepath.Join(base, path)
	}
	return filepath.Clean(path), nil
}

// Args returns the config as launcher and Chromium flags. Flags the user types come later, so they
// win.
func (c *Config) Args() []string {
	args := []string{"--user-data-dir=" + c.UserDataDir}
	add := func(flag, value string) {
		if value != "" {
			args = append(args, flag+"="+value)
		}
	}
	addInt := func(flag string, value int) {
		if value != 0 {
			add(flag, strconv.Itoa(value))
		}
	}
	if c.Headless {
		args = append(args, "--headless=new")
	}
	if w := c.Window; w != nil {
		add("--window-size", fmt.Sprintf("%d,%d", w.Width, w.Height))
	}
	add("--proxy-server", c.Proxy)
	if s := c.Spoof; s != nil {
		add("--argentum-os", s.OS)
		add("--argentum-seed", strconv.FormatInt(s.Seed, 10))
		if s.GeoIP {
			args = append(args, "--argentum-geoip")
		}
		add("--argentum-geoip-db", s.GeoIPDatabase)
	}
	if c.MCP.Enabled != nil && !*c.MCP.Enabled {
		args = append(args, "--disable-mcp")
	}
	addInt("--mcp-port", c.MCP.Port)
	if c.MCP.Isolated {
		args = append(args, "--mcp-isolated")
	}
	for _, dir := range c.MCP.AllowUploadDirs {
		add("--mcp-allow-upload-dir", dir)
	}
	if c.MCP.DOMOnDisk {
		args = append(args, "--mcp-dom-on-disk")
	}
	add("--mcp-download-dir", c.MCP.DownloadDir)
	addInt("--mcp-max-sessions", c.MCP.MaxSessions)
	addInt("--mcp-max-tabs-per-agent", c.MCP.MaxTabsPerAgent)
	addInt("--mcp-max-total-tabs", c.MCP.MaxTotalTabs)
	return append(args, c.Flags...)
}

// SettingsID identifies the settings a running browser was started with. Two files with the same
// settings have the same ID. The name, description, and start pages do not count.
func (c *Config) SettingsID() (string, error) {
	s := struct {
		Config
		LoadExtensions []string `json:"loadExtensions,omitempty"` // What Extensions comes down to.
	}{*c, c.LoadExtensions}
	s.Name, s.Description, s.StartURLs, s.Extensions = "", "", nil, nil
	data, err := json.Marshal(s)
	if err != nil {
		return "", err
	}
	// Decoding and encoding again puts the keys of overrides in order.
	var doc any
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.UseNumber()
	if err := dec.Decode(&doc); err != nil {
		return "", err
	}
	if data, err = json.Marshal(doc); err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

// ApplyTo writes the config's screen and overrides onto a generated fingerprint.
func (c *Config) ApplyTo(cfg *config.MaskConfig) error {
	if s := c.Screen; s != nil {
		taskbar := cfg.Screen.Height - cfg.Screen.AvailHeight
		cfg.Screen.Width, cfg.Screen.AvailWidth = s.Width, s.Width
		cfg.Screen.Height, cfg.Screen.AvailHeight = s.Height, max(s.Height-taskbar, 1)
		cfg.Screen.DevicePixelRatio = s.Scale
	}
	if c.Spoof == nil {
		return nil
	}
	return c.Spoof.applyOverrides(cfg)
}

func (s *Spoof) applyOverrides(cfg *config.MaskConfig) error {
	if len(s.Overrides) == 0 {
		return nil
	}
	// Decoding into a filled list would mix old and new entries, so overridden lists start empty.
	var set config.MaskConfig
	if err := strictDecode(s.Overrides, &set); err != nil {
		return fmt.Errorf("spoof.overrides: %w", err)
	}
	if set.ClientHints.Brands != nil {
		cfg.ClientHints.Brands = nil
	}
	if set.MediaDevices != nil {
		cfg.MediaDevices = nil
	}
	if set.Voices != nil {
		cfg.Voices = nil
	}
	return strictDecode(s.Overrides, cfg)
}
