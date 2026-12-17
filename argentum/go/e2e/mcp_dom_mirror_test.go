package e2e

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestMCP_DOMMirrorFollowsPage checks that a live mirror matches the page once the page is quiet.
func TestMCP_DOMMirrorFollowsPage(t *testing.T) {
	url := servePage(t, `<!doctype html><body><button id="b" onclick="document.title='clicked'">b</button>
<input id="text" value="start"><input id="one" type="radio" name="r" checked><input id="two" type="radio" name="r">
<textarea id="area">old</textarea><select><option id="first">1<option id="second">2</select>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	mirror := func(t *testing.T) (*promptsFixture, func() string) {
		t.Helper()
		f := openTab(t, ctx, inst, "agent-mirror", url)
		path, _ := f.call("dom_mirror", map[string]any{"live": true})["path"].(string)
		return f, func() string {
			b, _ := os.ReadFile(path) // It may be missing for a moment while it is replaced.
			return string(b)
		}
	}
	waitFor := func(t *testing.T, read func() string, ok func(string) bool) string {
		t.Helper()
		var got string
		for deadline := time.Now().Add(4 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if got = read(); ok(got) {
				return got
			}
		}
		t.Fatalf("the mirror did not follow the page:\n%s", got)
		return ""
	}
	tag := func(xml, id string) string {
		return regexp.MustCompile(`<[^>]* id="` + id + `"[^>]*>`).FindString(xml)
	}

	t.Run("form_state", func(t *testing.T) {
		f, read := mirror(t)
		f.call("mouse_click", map[string]any{"selector": "#two"})
		f.eval(`text.value = "typed"; area.value = "long text"; second.selected = true; document.body.append("MARKER"); 0`)
		xml := waitFor(t, read, func(xml string) bool { return strings.Contains(xml, "MARKER") })
		if got := tag(xml, "text"); !strings.Contains(got, `value="typed"`) {
			t.Errorf("the mirror has an old value: %s", got)
		}
		if got := tag(xml, "area"); !strings.Contains(got, `value="long text"`) {
			t.Errorf("the mirror has an old text: %s", got)
		}
		if first, second := tag(xml, "first"), tag(xml, "second"); strings.Contains(first, "selected") || !strings.Contains(second, "selected") {
			t.Errorf("the mirror has an old option: %s %s", first, second)
		}
		if one, two := tag(xml, "one"), tag(xml, "two"); strings.Contains(one, "checked") || !strings.Contains(two, "checked") {
			t.Errorf("the mirror has an old selection: %s %s", one, two)
		}
	})
}

// TestMCP_DOMMirrorLocation checks that the mirror is in RAM on Linux unless asked otherwise, and that
// closing the browser leaves nothing behind.
func TestMCP_DOMMirrorLocation(t *testing.T) {
	url := servePage(t, `<button id="b">b</button>`)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, onDisk := range []bool{false, true} {
		var args []string
		if onDisk {
			args = []string{"--mcp-dom-on-disk"}
		}
		inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: args})
		f := openTab(t, ctx, inst, "agent-mirror", url)
		path, _ := f.call("dom_mirror", nil)["path"].(string)
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		inData := strings.HasPrefix(path, filepath.Join(inst.UserDataDir, "mcp-dom"))
		if wantDisk := onDisk || runtime.GOOS != "linux"; inData != wantDisk {
			t.Errorf("onDisk=%v: the mirror is at %s", onDisk, path)
		}
		_ = inst.Cmd.Process.Signal(os.Interrupt)
		for deadline := time.Now().Add(6 * time.Second); ; time.Sleep(50 * time.Millisecond) {
			if _, err := os.Stat(filepath.Dir(path)); os.IsNotExist(err) {
				break
			} else if time.Now().After(deadline) {
				t.Errorf("%s is still there after closing", filepath.Dir(path))
				break
			}
		}
	}
}
