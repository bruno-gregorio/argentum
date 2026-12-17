package e2e

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// TestMCP_PageReading checks that what the reading tools return is complete and in reading order.
func TestMCP_PageReading(t *testing.T) {
	url := servePage(t, `<!doctype html><body><button id="b">b</button>
<label>Left<input type="radio" name="side" checked></label>
<label>Right<input type="radio" name="side"></label>
<label>Agree<input type="checkbox" checked></label>
<section><h2>First</h2><p>one</p></section><section><h2>Second</h2><p>two</p></section>
<p id="long"></p><script>document.getElementById("long").textContent = "x".repeat(300) + "END"</script>`)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := openTab(t, ctx, inst, "agent-reading", url)

	t.Run("dom_query_says_when_text_is_cut", func(t *testing.T) {
		out, _ := json.Marshal(f.call("dom_query", map[string]any{"selector": "#long"}))
		if got := string(out); !strings.Contains(got, "END") && !strings.Contains(got, "truncated") {
			t.Errorf("dom_query cut the text without saying so: %s", got)
		}
	})

	snapshot, _ := f.call("page_snapshot", nil)["snapshot"].(string)
	t.Run("page_snapshot_is_in_reading_order", func(t *testing.T) {
		at := 0
		for _, want := range []string{`button "b"`, `StaticText "b"`, `radio "Left"`, `radio "Right"`, `checkbox "Agree"`,
			`heading "First"`, `StaticText "one"`, `heading "Second"`, `StaticText "two"`} {
			i := strings.Index(snapshot[at:], want)
			if i < 0 {
				t.Fatalf("%s is missing or out of order:\n%s", want, snapshot)
			}
			at += i + len(want)
		}
	})
	t.Run("page_snapshot_shows_checked_state", func(t *testing.T) {
		for _, line := range strings.Split(snapshot, "\n") {
			for control, checked := range map[string]bool{`radio "Left"`: true, `radio "Right"`: false, `checkbox "Agree"`: true} {
				if strings.Contains(line, control) && strings.Contains(line, "checked") != checked {
					t.Errorf("want checked=%v: %s", checked, line)
				}
			}
		}
	})
}
