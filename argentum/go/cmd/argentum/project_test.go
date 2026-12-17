package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/project"
)

func TestProjectConfigBecomesFlags(t *testing.T) {
	tmp := t.TempDir()
	for _, env := range []string{"XDG_CONFIG_HOME", "AppData", "HOME"} {
		t.Setenv(env, tmp)
	}
	write := func(content string) string {
		t.Helper()
		if err := os.WriteFile(filepath.Join(tmp, "argentum.yaml"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return tmp
	}
	dir := write("name: app\nheadless: true\nproxy: http://file:1\nscreen: {width: 1000, height: 500, scale: 2}\nstartUrls: [https://a.example]")

	prepare := func(args ...string) LaunchSpec {
		t.Helper()
		spec, err := PrepareLaunch(t.Context(), "/x/usr/bin/argentum", args, nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		return spec
	}
	spec := prepare("--config="+dir, "--proxy-server=http://typed:2")
	line := strings.Join(spec.Args, " ")
	if !strings.Contains(line, "--screen-info={2000x1000 devicePixelRatio=2 workAreaBottom=0}") || !hasSwitch(spec.Args, "headless") {
		t.Errorf("args = %s", line)
	}
	if v, _ := switchValue(spec.Args, "proxy-server"); v != "http://typed:2" || spec.Options.Proxy != v {
		t.Errorf("typed flags must win: %s, %+v", line, spec.Options.Proxy)
	}
	if spec.Options.UserDataDir != spec.Options.Project.UserDataDir {
		t.Errorf("user data dir = %q", spec.Options.UserDataDir)
	}
	if got := withStartURLs(spec.Args, spec.Options.Project); got[len(got)-1] != "https://a.example" {
		t.Errorf("start page missing: %q", got)
	}
	if got := withStartURLs([]string{"https://b.example"}, spec.Options.Project); len(got) != 1 {
		t.Errorf("a typed page replaces the start pages: %q", got)
	}
	if spec := prepare("--config", dir, "--headed"); hasSwitch(spec.Args, "headless") || !spec.Options.Headed {
		t.Errorf("--headed kept headless: %q", spec.Args)
	}

	write("name: app\nscreen: {width: 1000, height: 500}\nspoof: {os: windows, locale: pt-BR, timezone: America/Sao_Paulo}")
	cfg, err := loadMaskConfigSource(prepare("--config=" + dir).ConfigJSON)
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Screen.Width != 1000 || cfg.Navigator.Language != "pt-BR" || cfg.Timezone != "America/Sao_Paulo" || cfg.Navigator.Platform != "Win32" {
		t.Errorf("fingerprint = %+v", cfg)
	}

	// A project's folder is enough, unless the user picked other browser data.
	for _, tt := range []struct {
		args []string
		used bool
	}{{nil, true}, {[]string{"--user-data-dir=/other"}, false}, {[]string{"--new-instance"}, false}, {[]string{"--mcp-stdio", "--user-data-dir=/other"}, true}} {
		if _, c, _, err := applyProject(tt.args, dir); err != nil || (c != nil) != tt.used {
			t.Errorf("%q: project %v, %v", tt.args, c, err)
		}
	}
	// A global MCP command's settings are for folders without a file. Its other flags still count.
	args, p, _, err := applyProject([]string{"--mcp-stdio", "--headless", "--user-data-dir=/other", "--mcp-port", "1", "--argentum-os=linux", "--no-sandbox", "https://x"}, dir)
	if err != nil {
		t.Fatal(err)
	}
	if want := append(p.Args(), "--mcp-stdio", "--no-sandbox", "https://x"); !slices.Equal(args, want) {
		t.Errorf("args = %q, want %q", args, want)
	}
	if args, _, _, _ := applyProject([]string{"--mcp-stdio", "--headless", "--user-data-dir=/other"}, t.TempDir()); len(args) != 3 {
		t.Errorf("without a file, args = %q", args)
	}
	if _, _, _, err := applyProject([]string{"--config=" + dir, "--user-data-dir=/other"}, ""); err == nil {
		t.Error("--config with --user-data-dir must fail")
	}
}

// TestMain keeps the user's own extensions file out of the tests.
func TestMain(m *testing.M) {
	tmp, err := os.MkdirTemp("", "argentum-config-*")
	if err != nil {
		panic(err)
	}
	for _, env := range []string{"XDG_CONFIG_HOME", "AppData", "HOME"} {
		_ = os.Setenv(env, tmp)
	}
	code := m.Run()
	_ = os.RemoveAll(tmp)
	os.Exit(code)
}

func TestWithExtensions(t *testing.T) {
	p := &project.Config{LoadExtensions: []string{"/a", "/b"}}
	for _, c := range []struct {
		p          *project.Config
		args, want []string
	}{
		{p, []string{"--x", "url"}, []string{"--load-extension=/a,/b", "--x", "url"}},
		{p, []string{"--load-extension=/b,/c", "--x", "--", "--load-extension=/d"}, []string{"--load-extension=/a,/b,/c", "--x", "--", "--load-extension=/d"}},
		{&project.Config{}, []string{"--load-extension=/c"}, []string{"--load-extension=/c"}},
		{nil, []string{"--x"}, []string{"--x"}},
		{p, []string{"--version"}, []string{"--version"}},
	} {
		if got, err := withExtensions(c.args, c.p); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("withExtensions(%q) = %q, %v, want %q", c.args, got, err, c.want)
		}
	}
}

func TestHeadlessScreenMatchesSpoofedComputer(t *testing.T) {
	_, c, _, err := applyProject([]string{"--config=" + writeProject(t, "name: app")}, "")
	if err != nil {
		t.Fatal(err)
	}
	cfg := config.DefaultWindowsTestProfile(1)
	if got := withProjectScreen(nil, c, &cfg); len(got) != 1 || got[0] != "--screen-info={1920x1080 devicePixelRatio=1 workAreaBottom=40}" {
		t.Errorf("got %q", got)
	}
	if got := withProjectScreen(nil, c, nil); len(got) != 0 {
		t.Errorf("no screen asked for, got %q", got)
	}
}

func TestInstanceLock(t *testing.T) {
	path := filepath.Join(t.TempDir(), "lock")
	first, err := openLocked(path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := openLocked(path); !errors.Is(err, errLocked) {
		t.Fatalf("second lock: %v", err)
	}
	_ = first.Close()
	again, err := openLocked(path)
	if err != nil {
		t.Fatal(err)
	}
	_ = again.Close()
}

func writeProject(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "argentum.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
