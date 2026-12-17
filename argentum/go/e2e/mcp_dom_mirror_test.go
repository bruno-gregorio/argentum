package e2e

import (
	"context"
	"os"
	"regexp"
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
