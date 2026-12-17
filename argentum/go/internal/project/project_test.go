package project

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
)

// isolate points the user's config and home folders at a temporary one and returns Dir().
func isolate(t *testing.T) string {
	t.Helper()
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range []string{"XDG_CONFIG_HOME", "AppData", "HOME", "USERPROFILE"} {
		t.Setenv(env, tmp)
	}
	dir, err := Dir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
}

func write(t *testing.T, path, content string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestJSONAndYAMLAreEquivalent(t *testing.T) {
	data := isolate(t)
	root := filepath.Dir(data)
	abs := filepath.ToSlash(filepath.Join(root, "abs")) // "/abs" alone is not absolute on Windows.
	yml := write(t, filepath.Join(root, "y", "argentum.yaml"), `
# A comment.
name: shop
headless: true
screen: {width: 1600, height: 900, scale: 1.5}
window: {width: 1200, height: 800}
proxy: socks5://127.0.0.1:1080
spoof:
  os: windows
  seed: 1234567890123456789
  geoip: true
  geoipDatabase: ~/geo.mmdb
mcp:
  port: 10900
  isolated: true
  allowUploadDirs: [uploads, "`+abs+`"]
  maxSessions: 3
  domOnDisk: true
flags:
  - --disable-gpu
`)
	jsn := write(t, filepath.Join(root, "j", "argentum.json"), `{
"name":"shop","headless":true,"screen":{"width":1600,"height":900,"scale":1.5},"window":{"width":1200,"height":800},
"proxy":"socks5://127.0.0.1:1080","spoof":{"os":"windows","seed":1234567890123456789,"geoip":true,"geoipDatabase":"~/geo.mmdb"},
"mcp":{"port":10900,"isolated":true,"allowUploadDirs":["uploads","`+abs+`"],"maxSessions":3,"domOnDisk":true},"flags":["--disable-gpu"]}`)
	for _, file := range []string{yml, jsn} {
		c, err := Load(filepath.Dir(file))
		if err != nil {
			t.Fatal(err)
		}
		want := []string{
			"--user-data-dir=" + filepath.Join(data, "shop"), "--headless=new", "--window-size=1200,800",
			"--proxy-server=socks5://127.0.0.1:1080", "--argentum-os=windows", "--argentum-seed=1234567890123456789",
			"--argentum-geoip", "--argentum-geoip-db=" + filepath.Join(root, "geo.mmdb"), "--mcp-port=10900", "--mcp-isolated",
			"--mcp-allow-upload-dir=" + filepath.Join(filepath.Dir(file), "uploads"), "--mcp-allow-upload-dir=" + filepath.FromSlash(abs),
			"--mcp-dom-on-disk", "--mcp-max-sessions=3", "--disable-gpu",
		}
		if got := c.Args(); !reflect.DeepEqual(got, want) {
			t.Errorf("%s:\n got %q\nwant %q", file, got, want)
		}
	}
}

func TestRejectsMistakes(t *testing.T) {
	file := filepath.Join(isolate(t), "..", "argentum.yaml")
	for content, want := range map[string]string{
		"headless: true":                                          "name",
		"name: Bad Name":                                          "name",
		"name: ../other":                                          "name",
		"name: a\nheadles: true":                                  `unknown field "headles"`,
		"name: a\nscreen: {width: 10}":                            "screen",
		"name: a\nflags: [--user-data-dir=/x]":                    "user-data-dir",
		"name: a\nflags: [disable-gpu]":                           "must start with --",
		"name: a\nstartUrls: [--no-sandbox]":                      "not a URL",
		"name: a\nspoof: {os: beos}":                              "beos",
		"name: a\nspoof: {geoip: true, locale: pt-BR}":            "geoip",
		"name: a\nspoof: {overrides: {navigator: {userAgnt: x}}}": "userAgnt",
		"name: a\nmcp: {port: 70000}":                             "port",
		"name: a\nname: b":                                        "already defined",
		"":                                                        "name",
	} {
		_, err := Parse(write(t, file, content))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want one about %q", content, err, want)
		}
	}
}

func TestSpoofing(t *testing.T) {
	file := filepath.Join(isolate(t), "..", "argentum.yaml")
	parse := func(content string) *Config {
		t.Helper()
		c, err := Parse(write(t, file, content))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	a, b := parse("name: a\nspoof: {}").Spoof.Seed, parse("name: b\nspoof: {}").Spoof.Seed
	if a <= 0 || b <= 0 || a == b || a != parse("name: a\nspoof: {}").Spoof.Seed {
		t.Fatalf("seeds must be stable and differ between projects: %d, %d", a, b)
	}

	cfg := config.DefaultWindowsTestProfile(1)
	gpu := cfg.WebGL
	c := parse("name: a\nscreen: {width: 1366, height: 768, scale: 2}\nspoof: {overrides: {navigator: {hardwareConcurrency: 32}, mediaDevices: [{kind: videoinput}]}}")
	if err := c.ApplyTo(&cfg); err != nil {
		t.Fatal(err)
	}
	if want := (config.ScreenConfig{Width: 1366, Height: 768, AvailWidth: 1366, AvailHeight: 728, ColorDepth: 24, DevicePixelRatio: 2}); cfg.Screen != want {
		t.Errorf("screen = %+v, want %+v", cfg.Screen, want)
	}
	if cfg.Navigator.HardwareConcurrency != 32 || cfg.Navigator.Platform != "Win32" || cfg.WebGL != gpu {
		t.Errorf("overrides must change only what they name: %+v", cfg.Navigator)
	}
	if want := []config.MediaDeviceConfig{{Kind: "videoinput"}}; !reflect.DeepEqual(cfg.MediaDevices, want) {
		t.Errorf("overridden lists must not keep old entries: %+v", cfg.MediaDevices)
	}
}

func TestSettingsID(t *testing.T) {
	root := filepath.Dir(isolate(t))
	id := func(file, content string) string {
		t.Helper()
		c, err := Parse(write(t, filepath.Join(root, file), content))
		if err != nil {
			t.Fatal(err)
		}
		got, err := c.SettingsID()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	base := id("a/argentum.yaml", "name: app\nscreen: {width: 800, height: 600}\nspoof: {overrides: {seed: 1234567890123456789, locale: pt-BR}}")
	same := id("b/argentum.json", `{"name":"app","description":"x","startUrls":["a.example"],
		"spoof":{"overrides":{"locale":"pt-BR", "seed":1234567890123456789}},"screen":{"height":600,"width":800,"scale":1}}`)
	if same != base {
		t.Error("the same settings must match across files and formats")
	}
	for _, other := range []string{
		"name: app\nscreen: {width: 801, height: 600}\nspoof: {overrides: {seed: 1234567890123456789, locale: pt-BR}}",
		"name: app\nscreen: {width: 800, height: 600}\nspoof: {overrides: {seed: 1234567890123456788, locale: pt-BR}}",
		"name: app\nproxy: http://p:1",
	} {
		if id("c/argentum.yaml", other) == base {
			t.Errorf("different settings must not match: %s", other)
		}
	}
}

func TestDiscover(t *testing.T) {
	root := filepath.Dir(isolate(t))
	repo := filepath.Join(root, "repo")
	file := write(t, filepath.Join(repo, "argentum.yaml"), "name: app")
	sub := filepath.Join(repo, "src", "pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if c, err := Discover(sub); err != nil || c != nil {
		t.Fatalf("outside a repository only the folder itself counts: %v, %v", c, err)
	}
	if err := os.Mkdir(filepath.Join(repo, ".git"), 0o755); err != nil {
		t.Fatal(err)
	}
	c, err := Discover(sub)
	if err != nil || c == nil || c.Path != file || !c.Discovered {
		t.Fatalf("Discover = %+v, %v", c, err)
	}

	for _, risky := range []string{"flags: [--no-sandbox]", "userDataDir: ~/other"} {
		write(t, file, "name: app\n"+risky)
		if _, err := Discover(sub); err == nil || !strings.Contains(err.Error(), "--config=") {
			t.Errorf("found file with %q: error = %v", risky, err)
		}
		if _, err := Load(file); err != nil {
			t.Errorf("requested file with %q: %v", risky, err)
		}
	}
	write(t, filepath.Join(repo, "argentum.json"), "{}")
	if _, err := Discover(sub); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Errorf("two files: error = %v", err)
	}
}
