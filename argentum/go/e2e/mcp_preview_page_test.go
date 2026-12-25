package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// previewOuter shows an app in an iframe of another site, like the preview page of a review tool. Its
// two bars leave the page 46 px taller than the window, which only a script can scroll.
const previewOuter = `<!doctype html><title>outer</title><style>
html{height:100%%} body{margin:0;height:100%%;overflow:hidden}
.bar{height:46px;background:#00aa00}
main{height:calc(100vh - 46px);overflow:auto;background:#ddd}
iframe{display:block;width:390px;height:843.5px;border:0;margin:12px auto}
</style><div class="bar" id="b"></div><div class="bar" style="background:#0000ff"></div>
<main><iframe id="app" src="%s/app"></iframe></main>`

const previewApp = `<!doctype html><title>app</title><style>
body{margin:0;font:16px sans-serif} .gap{height:3000px} #panel{height:200px;overflow:auto;border:1px solid}
#red{width:100px;height:60px;background:#ff0000} button{touch-action:none}
@keyframes slide{from{transform:translateY(300px)}to{transform:none}}
#covered{position:relative;width:200px;height:40px} #cover{position:absolute;inset:0;background:#ccc}
</style>
<button id="pad">pad</button><canvas id="game" width="50" height="20"></canvas>
<a id="popup" href="/popup" target="_blank">popup</a>
<a id="wrapped" href="#" style="display:block;width:120px"><span id="inline" style="cursor:pointer">a link that wraps over some lines</span></a>
<input id="field" placeholder="Type a new task"><textarea id="area">first</textarea><input id="secret" type="password" value="hunter2">
<button id="opens">opens</button><button id="hidden" style="display:none">hidden</button>
<div id="flat" role="option" style="height:0;overflow:hidden">flat</div>
<div id="covered"><button id="under" style="width:200px;height:40px">under</button><div id="cover"></div></div>
<div id="panel"><div class="gap"></div><button id="deep">deep</button><div class="gap"></div></div>
<div class="gap"></div><button id="far">far</button><div id="red"></div><div class="gap"></div><button id="last">last</button>
<script>
window.log = []; const note = s => log.push(s);
for (const b of document.querySelectorAll("button")) b.addEventListener("click", () => note("click " + b.id));
inline.onclick = e => { e.preventDefault(); note("click inline"); };
for (const t of ["pointerdown","pointerup"]) pad.addEventListener(t, e => note(t + " " + e.pointerType));
const held = {}, frames = {};
addEventListener("keydown", e => { held[e.key] = true; if (e.repeat) frames.repeat = (frames.repeat||0)+1; });
addEventListener("keyup", e => { held[e.key] = false; });
pad.addEventListener("pointerdown", () => held.pad = true); pad.addEventListener("pointerup", () => held.pad = false);
(function tick() { for (const k in held) if (held[k]) frames[k] = (frames[k]||0)+1; requestAnimationFrame(tick); })();
opens.onclick = () => { const d = document.createElement("div"); d.id = "menu"; d.style.cssText = "animation:slide .4s ease-out;position:absolute;top:300px;left:20px";
  d.innerHTML = '<div id="choice" role="menuitem" style="width:150px;height:30px">Choice</div>'; d.onclick = () => note("click choice"); document.body.append(d); };
</script>`

type previewFixture struct {
	*promptsFixture
	server *httptest.Server
}

func openPreview(t *testing.T) previewFixture {
	t.Helper()
	var server *httptest.Server
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		switch r.URL.Path {
		case "/app":
			_, _ = io.WriteString(w, previewApp)
		case "/popup":
			_, _ = io.WriteString(w, `<title>popup</title><p>popup page</p><button onclick="window.close()" id="close">close</button>`)
		case "/slow": // Its text comes late, so that a reload is easy to catch halfway.
			_, _ = io.WriteString(w, `<title>slow</title>`)
			w.(http.Flusher).Flush()
			time.Sleep(700 * time.Millisecond)
			_, _ = io.WriteString(w, `<p>slow text</p>`)
		default:
			_, _ = fmt.Fprintf(w, previewOuter, strings.Replace(server.URL, "127.0.0.1", "localhost", 1))
		}
	}))
	t.Cleanup(server.Close)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{
		"--argentum-os=macos", "--screen-info={2880x1800 devicePixelRatio=2 workAreaBottom=50}"}})
	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
	t.Cleanup(cancel)
	f := previewFixture{openTab(t, ctx, inst, "agent-preview", server.URL), server}
	f.call("wait_for", map[string]any{"selector": "#last"})
	return f
}

// inApp evaluates an expression in the app's own world.
func (f previewFixture) inApp(expr string) any {
	f.t.Helper()
	return f.call("eval_js", map[string]any{"frame": "#app", "world": "page", "expression": expr})["value"]
}

func (f previewFixture) fails(tool string, args map[string]any) string {
	f.t.Helper()
	args["tab_id"] = f.tabID
	res, err := f.c.CallTool(f.ctx, tool, args)
	if err != nil {
		return err.Error()
	}
	if res.IsError && len(res.Content) > 0 {
		return res.Content[0].Text
	}
	return ""
}

// colorAt takes a screenshot and returns the color it shows at a point of the viewport.
func (f previewFixture) colorAt(args map[string]any, x, y float64) color.RGBA {
	f.t.Helper()
	args["tab_id"], args["format"] = f.tabID, "png"
	var meta struct {
		Origin struct{ X, Y float64 } `json:"origin"`
		ScaleX float64                `json:"scale_x"`
		ScaleY float64                `json:"scale_y"`
	}
	res := mustCallToolJSON(f.t, f.ctx, f.c, "screenshot", args, &meta)
	data, err := base64.StdEncoding.DecodeString(res.Content[1].Data)
	if err != nil {
		f.t.Fatal(err)
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		f.t.Fatal(err)
	}
	p := image.Pt(int((x-meta.Origin.X)*meta.ScaleX), int((y-meta.Origin.Y)*meta.ScaleY))
	r, g, b, _ := img.At(p.X, p.Y).RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), 255}
}

func near(a, b color.RGBA) bool {
	d := func(x, y uint8) bool { return abs(float64(x)-float64(y)) < 24 }
	return d(a.R, b.R) && d(a.G, b.G) && d(a.B, b.B)
}

func (f previewFixture) logged(want string) bool {
	out, _ := json.Marshal(f.inApp("log"))
	return strings.Contains(string(out), `"`+want+`"`)
}

func TestMCP_PreviewPage(t *testing.T) {
	f := openPreview(t)
	num := func(v any) float64 { n, _ := v.(float64); return n }
	reset := func() {
		f.inApp(`log.length = 0; for (const k in frames) delete frames[k]; scrollTo(0,0); panel.scrollTop = 0; document.getElementById("menu")?.remove(); 0`)
		f.eval(`document.scrollingElement.scrollTop = 0; document.querySelector("main").scrollTop = 0; 0`)
		time.Sleep(150 * time.Millisecond)
	}
	sub := func(name string, fn func(t *testing.T)) {
		t.Run(name, func(t *testing.T) {
			defer func(old *testing.T) { f.t = old }(f.t)
			f.t = t
			fn(t)
		})
	}
	run := func(name string, fn func(t *testing.T)) {
		sub(name, func(t *testing.T) { reset(); fn(t) })
	}

	run("click_scrolls_to_its_target", func(t *testing.T) {
		for _, id := range []string{"far", "deep", "last", "inline"} {
			f.call("mouse_click", map[string]any{"selector": "#" + id})
			if !f.logged("click " + id) {
				t.Errorf("#%s got no click: %v", id, f.inApp("log"))
			}
		}
	})
	run("click_by_ref_scrolls_too", func(t *testing.T) {
		snap, _ := f.call("page_snapshot", nil)["snapshot"].(string)
		for _, line := range strings.Split(snap, "\n") {
			if strings.Contains(line, `button "last"`) {
				ref := line[strings.Index(line, "[")+1 : strings.Index(line, "]")]
				f.call("mouse_click", map[string]any{"ref": ref})
			}
		}
		if !f.logged("click last") {
			t.Errorf("no click: %v", f.inApp("log"))
		}
	})
	run("click_right_after_wheel", func(t *testing.T) {
		f.inApp(`scrollTo(0, 2800); 0`)
		f.call("mouse_wheel", map[string]any{"x": 720, "y": 300, "delta_y": 300, "steps": 2})
		f.call("mouse_click", map[string]any{"selector": "#far"})
		if !f.logged("click far") {
			t.Errorf("no click: %v", f.inApp("log"))
		}
	})
	run("click_waits_for_an_animation", func(t *testing.T) {
		f.call("mouse_click", map[string]any{"selector": "#opens"})
		f.call("mouse_click", map[string]any{"selector": "#choice"})
		if !f.logged("click choice") {
			t.Errorf("no click: %v", f.inApp("log"))
		}
	})
	run("click_reports_what_it_cannot_hit", func(t *testing.T) {
		for _, id := range []string{"hidden", "flat"} {
			if msg := f.fails("mouse_click", map[string]any{"selector": "#" + id}); !strings.Contains(msg, "not visible") {
				t.Errorf("#%s: %q", id, msg)
			}
		}
		out, _ := json.Marshal(f.call("mouse_click", map[string]any{"selector": "#under"}))
		if !strings.Contains(string(out), "covered_by") || !strings.Contains(string(out), "cover") {
			t.Errorf("covered button: %s", out)
		}
		out, _ = json.Marshal(f.call("mouse_click", map[string]any{"selector": "#pad"}))
		if strings.Contains(string(out), "covered_by") {
			t.Errorf("free button: %s", out)
		}
	})
	run("move_scrolls_to_its_target", func(t *testing.T) {
		if y := num(f.call("mouse_move", map[string]any{"selector": "#far"})["y"]); y < 0 || y > 788 {
			t.Errorf("pointer at y=%v", y)
		}
	})
	run("pointer_events_reach_the_app", func(t *testing.T) {
		f.call("mouse_click", map[string]any{"selector": "#pad"})
		f.call("touch_tap", map[string]any{"selector": "#pad"})
		for _, want := range []string{"pointerdown mouse", "pointerup mouse", "pointerdown touch", "pointerup touch"} {
			if !f.logged(want) {
				t.Errorf("no %s: %v", want, f.inApp("log"))
			}
		}
	})
	run("taps_last_at_least_one_frame", func(t *testing.T) {
		for range 5 {
			f.call("key_press", map[string]any{"key": "j"})
			f.call("mouse_click", map[string]any{"selector": "#pad"})
			f.call("touch_tap", map[string]any{"selector": "#pad"})
		}
		if j, pad := num(f.inApp("frames.j||0")), num(f.inApp("frames.pad||0")); j < 5 || pad < 10 {
			t.Errorf("a loop that reads the state each frame saw key j in %v frames of 5 taps, the pad in %v of 10", j, pad)
		}
	})
	run("held_key_repeats_like_a_keyboard", func(t *testing.T) {
		f.call("input_sequence", map[string]any{"steps": []map[string]any{
			{"type": "key_down", "key": "d"}, {"type": "wait", "duration_ms": 900}, {"type": "key_up", "key": "d"}}})
		if d, r := num(f.inApp("frames.d||0")), num(f.inApp("frames.repeat||0")); d < 40 || r < 5 {
			t.Errorf("held for %v frames with %v repeats", d, r)
		}
	})

	red, blue := color.RGBA{255, 0, 0, 255}, color.RGBA{0, 0, 255, 255}
	run("screenshots_agree_with_layout_when_scrolled", func(t *testing.T) {
		f.eval(`document.scrollingElement.scrollTop = 46; 0`)
		time.Sleep(150 * time.Millisecond)
		clip := map[string]any{"x": 0, "y": 0, "width": 1000, "height": 700}
		for name, args := range map[string]map[string]any{"viewport": {}, "clip": {"clip": clip}} {
			if got := f.colorAt(args, 20, 20); !near(got, blue) {
				t.Errorf("%s shows %v at the top, want the second bar", name, got)
			}
		}
	})
	run("element_screenshot_shows_the_element", func(t *testing.T) {
		var meta struct {
			Origin struct{ X, Y float64 } `json:"origin"`
		}
		mustCallToolJSON(t, f.ctx, f.c, "screenshot", map[string]any{"tab_id": f.tabID, "selector": "#red"}, &meta)
		if got := f.colorAt(map[string]any{"selector": "#red"}, meta.Origin.X+50, meta.Origin.Y+5); !near(got, red) {
			t.Errorf("top of the element is %v, want red", got)
		}
	})
	run("screenshot_shows_the_last_click", func(t *testing.T) {
		f.eval(`document.querySelector(".bar").onclick = e => { e.target.style.background = e.target.style.background ? "" : "#ff0000" }; 0`)
		stale := 0
		for i := range 12 {
			f.call("mouse_click", map[string]any{"x": 700, "y": 20})
			want := red
			if i%2 == 1 {
				want = color.RGBA{0, 170, 0, 255}
			}
			if !near(f.colorAt(map[string]any{}, 20, 20), want) {
				stale++
			}
		}
		if stale > 0 {
			t.Errorf("%d of 12 screenshots were from before the click", stale)
		}
	})

	run("rects_far_inside_a_frame_are_exact", func(t *testing.T) {
		q, _ := json.Marshal(f.call("dom_query", map[string]any{"selector": "#last"}))
		var out struct {
			Elements []struct {
				Rect struct{ Y float64 } `json:"rect"`
			} `json:"elements"`
		}
		_ = json.Unmarshal(q, &out)
		want := num(f.inApp(`last.getBoundingClientRect().y`)) + num(f.call("eval_js", map[string]any{"expression": `document.querySelector("#app").getBoundingClientRect().y`})["value"])
		if len(out.Elements) != 1 || abs(out.Elements[0].Rect.Y-want) > 0.6 {
			t.Errorf("rect %+v, want y=%v", out.Elements, want)
		}
	})
	run("reading_form_fields", func(t *testing.T) {
		f.inApp(`area.value = "typed words"; 0`)
		q, _ := json.Marshal(f.call("dom_query", map[string]any{"selector": "#field, #area"}))
		if !strings.Contains(string(q), "Type a new task") || !strings.Contains(string(q), "typed words") {
			t.Errorf("dom_query: %s", q)
		}
		mirror := f.call("dom_mirror", nil)
		path, _ := mirror["path"].(string)
		if xml, err := os.ReadFile(path); err != nil || !strings.Contains(string(xml), "typed words") {
			t.Errorf("dom_mirror has no typed text: %v %v", mirror, err)
		}
		for query, want := range map[string]float64{"typed words": 1, "Type a new": 1, "hunter2": 0} {
			if got := num(f.call("find_in_page", map[string]any{"query": query})["count"]); got != want {
				t.Errorf("find_in_page %q = %v, want %v", query, got, want)
			}
		}
	})
	run("snapshot_shows_a_menu_that_just_opened", func(t *testing.T) {
		f.call("mouse_click", map[string]any{"selector": "#opens"})
		snap, _ := f.call("page_snapshot", nil)["snapshot"].(string)
		if !strings.Contains(snap, `menuitem "Choice"`) {
			t.Errorf("no menu:\n%s", snap)
		}
		if strings.Contains(snap, "InlineTextBox") {
			t.Error("each text is listed twice")
		}
	})

	sub("loading_waits_for_the_new_page", func(t *testing.T) {
		var tab struct {
			ID string `json:"tab_id"`
		}
		mustCallToolJSON(t, f.ctx, f.c, "tab_create", map[string]any{"url": f.server.URL + "/slow"}, &tab)
		read := func() string {
			var snap struct{ Snapshot string }
			mustCallToolJSON(t, f.ctx, f.c, "page_snapshot", map[string]any{"tab_id": tab.ID}, &snap)
			return snap.Snapshot
		}
		if got := read(); !strings.Contains(got, "slow text") {
			t.Errorf("after tab_create: %s", got)
		}
		mustCallToolJSON(t, f.ctx, f.c, "navigate", map[string]any{"tab_id": tab.ID, "url": f.server.URL + "/popup"}, nil)
		for _, step := range [][2]string{{"go_back", "slow text"}, {"go_forward", "popup page"}, {"go_back", "slow text"}} {
			mustCallToolJSON(t, f.ctx, f.c, step[0], map[string]any{"tab_id": tab.ID}, nil)
			if got := read(); !strings.Contains(got, step[1]) {
				t.Errorf("after %s: %s", step[0], got)
			}
		}
		for range 3 {
			mustCallToolJSON(t, f.ctx, f.c, "reload", map[string]any{"tab_id": tab.ID}, nil)
			mustCallToolJSON(t, f.ctx, f.c, "wait_for", map[string]any{"tab_id": tab.ID, "text": "slow text"}, nil)
			var snap struct{ Snapshot string }
			mustCallToolJSON(t, f.ctx, f.c, "page_snapshot", map[string]any{"tab_id": tab.ID}, &snap)
			if !strings.Contains(snap.Snapshot, "slow text") {
				t.Errorf("wait_for saw the old page; the new one is:\n%s", snap.Snapshot)
			}
		}
		mustCallToolJSON(t, f.ctx, f.c, "tab_close", map[string]any{"tab_id": tab.ID}, nil)
	})
	sub("wait_for_rejects_an_unknown_tab", func(t *testing.T) {
		res, err := f.c.CallTool(f.ctx, "wait_for", map[string]any{"tab_id": "tab-999", "duration_ms": 10})
		if err == nil && !res.IsError {
			t.Error("no error")
		}
	})
	run("opened_tabs_are_listed", func(t *testing.T) {
		type tabInfo struct {
			ID    string `json:"tab_id"`
			Title string `json:"title"`
		}
		list := func() []tabInfo {
			var out struct {
				Tabs []tabInfo `json:"tabs"`
			}
			mustCallToolJSON(t, f.ctx, f.c, "tabs_list", map[string]any{}, &out)
			return out.Tabs
		}
		f.call("mouse_click", map[string]any{"selector": "#popup"})
		var popup string
		for deadline := time.Now().Add(5 * time.Second); popup == "" && time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			for _, tab := range list() {
				if tab.ID != f.tabID {
					popup = tab.ID
				}
			}
		}
		if popup == "" {
			t.Fatal("the popup is not listed")
		}
		mustCallToolJSON(t, f.ctx, f.c, "wait_for", map[string]any{"tab_id": popup, "text": "popup page"}, nil)
		mustCallToolJSON(t, f.ctx, f.c, "mouse_click", map[string]any{"tab_id": popup, "selector": "#close"}, nil)
		for deadline := time.Now().Add(5 * time.Second); len(list()) != 1; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("the popup closed itself, but the tabs are %+v", list())
			}
		}
	})
}
