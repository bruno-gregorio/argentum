package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestExtensions(t *testing.T) {
	dir := isolate(t)
	home := filepath.Dir(dir)
	if got, err := EnabledExtensions(nil); err != nil || got != nil {
		t.Fatalf("without a global file: %q, %v", got, err)
	}
	if _, err := EnabledExtensions(map[string]bool{"on": true}); err == nil || !strings.Contains(err.Error(), "extensions.yaml") {
		t.Errorf("override without a global file: %v", err)
	}

	on, off := filepath.Join(home, "on"), filepath.Join(dir, "off")
	write(t, filepath.Join(on, "manifest.json"), "{}")
	write(t, filepath.Join(off, "manifest.json"), "{}")
	global := write(t, filepath.Join(dir, "extensions.yaml"), "on: {path: ~/on}\noff: {path: off, enabled: false}\ngone: {path: /nowhere, enabled: false}")

	file := filepath.Join(home, "app", "argentum.yaml")
	parse := func(extensions string) *Config {
		t.Helper()
		c, err := Parse(write(t, file, "name: app\n"+extensions))
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	for settings, want := range map[string][]string{
		"":                                   {on},
		"extensions: {on: false, off: true}": {off},
		"extensions: {off: true}":            {off, on},
		"extensions: {on: false}":            nil,
	} {
		if got := parse(settings).LoadExtensions; !slices.Equal(got, want) {
			t.Errorf("%q loads %q, want %q", settings, got, want)
		}
	}

	// Only what is loaded counts when comparing with a running browser.
	id := func(c *Config) string {
		t.Helper()
		got, err := c.SettingsID()
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if id(parse("")) != id(parse("extensions: {on: true}")) || id(parse("")) == id(parse("extensions: {on: false}")) {
		t.Error("SettingsID must follow the loaded extensions")
	}

	for settings, want := range map[string]string{
		"extensions: {other: true}":       `"other" is not listed`,
		"extensions: {on: {path: /evil}}": "cannot unmarshal",
		"extensions: {gone: true}":        "not an unpacked extension",
	} {
		// A found file may only switch what the user listed.
		write(t, file, "name: app\n"+settings)
		if _, err := Discover(filepath.Dir(file)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want one about %q", settings, err, want)
		}
	}
	if err := os.Remove(global); err != nil {
		t.Fatal(err)
	}
	asJSON := write(t, filepath.Join(dir, "extensions.json"), `{"on": {"path": "~/on"}, "off": {"path": "off", "enabled": false}}`)
	if got, err := EnabledExtensions(map[string]bool{"off": true}); err != nil || !slices.Equal(got, []string{off, on}) {
		t.Errorf("extensions.json: %q, %v", got, err)
	}
	write(t, global, "{}")
	if _, err := EnabledExtensions(nil); err == nil || !strings.Contains(err.Error(), "only one") {
		t.Errorf("two global files: %v", err)
	}
	if err := os.Remove(asJSON); err != nil {
		t.Fatal(err)
	}
	for content, want := range map[string]string{
		"on: {enabled: true}":      "needs a path",
		"on: {path: a, enable: 1}": `unknown field "enable"`,
		`on: {path: "a,b"}`:        "comma",
	} {
		write(t, global, content)
		if _, err := EnabledExtensions(nil); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: error %v, want one about %q", content, err, want)
		}
	}
}
