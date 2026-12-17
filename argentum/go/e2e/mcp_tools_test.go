package e2e

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/media"
)

const toolsPage = `<!doctype html><title>tools</title><body style="margin:0;height:3000px">
<button id="b" style="position:absolute;left:100px;top:100px;width:100px;height:50px">b</button>
<script>
window.ev = [];
for (const k of ["mousedown", "mouseup", "dblclick", "contextmenu", "keydown", "keyup"])
  addEventListener(k, e => ev.push(k + ":" + (e.code || e.button)));
for (const k of ["touchstart", "touchend"]) addEventListener(k, () => ev.push(k));
addEventListener("mousemove", e => { window.mouse = e.clientX + "," + e.clientY; });
const take = () => ev.splice(0).join(" ");
</script>`

// serveTools serves toolsPage at / and /two, a frame page, and a download that stalls at /slow.
func serveTools(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(toolsPage))
	})
	mux.HandleFunc("/frame", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<script>console.warn("from the iframe")</script>`))
	})
	mux.HandleFunc("/fast", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="fast.bin"`)
		_, _ = w.Write(make([]byte, 1000))
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Disposition", `attachment; filename="slow.bin"`)
		w.Header().Set("Content-Length", "1000000")
		_, _ = w.Write(make([]byte, 5000))
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
		case <-time.After(30 * time.Second):
		}
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

func newToolsFixture(t *testing.T, extraArgs ...string) (*promptsFixture, string) {
	t.Helper()
	url := serveTools(t)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		WaitForMCP: true, Headless: true, ExtraArgs: append([]string{"--window-size=1200,900"}, extraArgs...),
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)
	return openTab(t, ctx, inst, "agent-tools", url+"/"), url
}

func TestMCP_HistoryAndStorage(t *testing.T) {
	f, base := newToolsFixture(t)
	f.call("navigate", map[string]any{"url": base + "/two"})
	f.call("go_back", nil)
	f.waitEval(`location.pathname`, "/")
	f.call("go_forward", nil)
	f.waitEval(`location.pathname`, "/two")

	f.eval(`localStorage.x = "1"; sessionStorage.y = "2"; 0`)
	if got := fmt.Sprint(f.call("storage_get", nil)["entries"]); got != "map[x:1]" {
		t.Errorf("localStorage = %s", got)
	}
	if got := fmt.Sprint(f.call("storage_get", map[string]any{"kind": "session"})["entries"]); got != "map[y:2]" {
		t.Errorf("sessionStorage = %s", got)
	}
}

func TestMCP_MouseTouchAndZoom(t *testing.T) {
	f, _ := newToolsFixture(t)
	for _, step := range []struct {
		tool string
		args map[string]any
		want string
	}{
		{"mouse_move", map[string]any{"x": 150, "y": 120}, ""},
		{"mouse_down", nil, "mousedown:0"},
		{"mouse_up", nil, "mouseup:0"},
		{"mouse_click", map[string]any{"selector": "#b", "button": "right"}, "mousedown:2 contextmenu:2 mouseup:2"},
		{"mouse_click", map[string]any{"selector": "#b", "click_count": 2}, "mousedown:0 mouseup:0 mousedown:0 mouseup:0 dblclick:0"},
		{"key_down", map[string]any{"key": "a"}, "keydown:KeyA"},
		{"keys_release_all", nil, "keyup:KeyA"},
		{"mouse_down", map[string]any{"x": 10, "y": 10, "button": "right"}, "mousedown:2 contextmenu:2"},
		{"keys_release_all", nil, "mouseup:2"},
		{"touch_tap", map[string]any{"x": 400, "y": 400}, "touchstart touchend"},
	} {
		t.Logf("%s %v", step.tool, step.args)
		f.eval(`take(); 0`)
		f.call(step.tool, step.args)
		// A tap also sends emulated mouse events, at a time of Chromium's choosing.
		f.waitEval(`ev.slice(0, `+fmt.Sprint(max(1, len(strings.Fields(step.want))))+`).join(" ")`, step.want)
	}
	f.call("mouse_move", map[string]any{"x": 150, "y": 120})
	f.waitEval(`window.mouse`, "150,120")
	f.call("mouse_wheel", map[string]any{"x": 300, "y": 300, "delta_y": 400})
	f.waitEval(`scrollY`, "400")
	f.eval(`scrollTo(0, 0); 0`)

	f.call("touch_pinch", map[string]any{"cx": 300, "cy": 300, "start_dist": 100, "end_dist": 300})
	f.waitEval(`visualViewport.scale > 1.5`, "true")

	// Clicks must still hit their element when the page is zoomed.
	f.call("navigate", map[string]any{"url": f.eval(`location.origin + "/two"`)})
	f.call("tab_zoom", map[string]any{"zoom": 2})
	f.eval(`take(); document.getElementById("b").onclick = () => { window.hit = true }; 0`)
	f.call("mouse_click", map[string]any{"selector": "#b"})
	f.waitEval(`window.hit`, "true")
}

func TestMCP_NetworkConditionsAndPermissions(t *testing.T) {
	f, _ := newToolsFixture(t)
	const probe = `fetch("/two").then(() => "online", () => "offline")`
	f.call("network_conditions", map[string]any{"offline": true})
	f.waitEval(probe, "offline")
	f.call("network_conditions", map[string]any{"offline": false})
	f.waitEval(probe, "online")

	const state = `navigator.permissions.query({name: "geolocation"}).then(p => p.state)`
	for _, setting := range []string{"granted", "denied"} {
		f.call("permission_respond", map[string]any{"permission": "geolocation", "setting": setting})
		f.waitEval(state, setting)
	}
}

func TestMCP_ConsoleMessages(t *testing.T) {
	f, base := newToolsFixture(t)
	f.eval(`console.log("before the first call"); 0`)
	has := func(want ...string) {
		t.Helper()
		var got string
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			got = fmt.Sprint(f.call("console_messages", nil))
			missing := 0
			for _, w := range want {
				if !strings.Contains(got, w) {
					missing++
				}
			}
			if missing == 0 {
				return
			}
		}
		t.Fatalf("console_messages = %s, want %q", got, want)
	}
	has("before the first call")
	f.eval(`console.error("bad", 7); setTimeout(() => { throw new Error("uncaught boom") }); 0`)
	has("bad 7", "uncaught boom")

	// An iframe in another process, loaded later.
	cross := strings.Replace(base, "127.0.0.1", "localhost", 1)
	f.eval(`document.body.append(Object.assign(document.createElement("iframe"), {src: "` + cross + `/frame"})); 0`)
	has("from the iframe")
}

// Reading the console turns on the CDP Runtime domain, which pages try to detect.
func TestMCP_ConsoleCaptureStaysUndetected(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := &promptsFixture{t: t, ctx: ctx, c: newInitializedMCPClient(t, ctx, inst, "agent-console", "task-1")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, f.c, "tab_create", nil, &tab)
	f.tabID = tab.ID
	f.call("console_messages", nil)
	f.call("navigate", map[string]any{"url": srv.URL + "/sites/automation"})
	f.waitEval(`!!(window.__DETECTION_RESULT__ && window.__DETECTION_RESULT__.done)`, "true")
	var report detectserver.SuiteReport
	if err := json.Unmarshal([]byte(f.eval(`JSON.stringify(window.__DETECTION_RESULT__)`)), &report); err != nil {
		t.Fatal(err)
	}
	if len(report.Checks) == 0 {
		t.Fatal("the automation page reported no checks")
	}
	for _, c := range report.Checks {
		if !c.Passed {
			t.Errorf("%s failed: %v", c.Name, c.Detail)
		}
	}
}

func TestMCP_DialogPoliciesAndPendingEvents(t *testing.T) {
	f, base := newToolsFixture(t)
	f.eval(`setTimeout(() => { window.answer = confirm("sure?") }); 0`)
	f.waitPending("dialog.opened", true)
	// Clients that cannot listen find open prompts in the next tool result.
	res := mustCallToolJSON(t, f.ctx, f.c, "tabs_list", nil, nil)
	if last := res.Content[len(res.Content)-1].Text; !strings.HasPrefix(last, "pending_events: ") || !strings.Contains(last, "sure?") {
		t.Errorf("tabs_list does not mention the open dialog: %s", last)
	}
	f.call("dialog_handle", map[string]any{"accept": false})
	f.waitEval(`window.answer`, "false")

	f.call("dialog_configure", map[string]any{"policy": "auto_dismiss"})
	f.eval(`window.answer = null; setTimeout(() => { window.answer = confirm("again?") }); 0`)
	f.waitEval(`window.answer`, "false")

	// beforeunload needs a user gesture on the page first.
	f.call("dialog_configure", map[string]any{"policy": "pause_and_notify"})
	f.call("mouse_click", map[string]any{"selector": "#b"})
	f.eval(`addEventListener("beforeunload", e => e.preventDefault()); setTimeout(() => { location.href = "` + base + `/two" }); 0`)
	f.waitPending("beforeunload", true)
	f.call("dialog_handle", map[string]any{"accept": true})
	f.waitEval(`location.pathname`, "/two")
}

func TestMCP_DownloadModes(t *testing.T) {
	f, _ := newToolsFixture(t)
	dir := filepath.Join(t.TempDir(), "new", "dir")
	f.call("download_configure", map[string]any{"dir": dir})
	wait := func(file, state string) string {
		t.Helper()
		var got string
		for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			var list struct {
				Downloads []struct {
					ID    string `json:"id"`
					State string `json:"state"`
					Name  string `json:"suggested_filename"`
				} `json:"downloads"`
			}
			res := mustCallToolJSON(t, f.ctx, f.c, "download_list", nil, &list)
			got = res.Content[0].Text
			for _, d := range list.Downloads {
				if d.Name == file && d.State == state {
					return d.ID
				}
			}
		}
		t.Fatalf("download_list = %s, want %s %s", got, file, state)
		return ""
	}
	files := func() int {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		return len(entries)
	}

	f.eval(`location.href = "/fast"; 0`)
	wait("fast.bin", "completed")
	if files() != 1 {
		t.Errorf("%d files in the configured directory, want 1", files())
	}

	f.eval(`location.href = "/slow"; 0`)
	id := wait("slow.bin", "inProgress")
	f.call("download_action", map[string]any{"download_id": id, "action": "cancel"})
	wait("slow.bin", "canceled")
	for deadline := time.Now().Add(5 * time.Second); files() != 1 && time.Now().Before(deadline); {
		time.Sleep(50 * time.Millisecond)
	}
	if files() != 1 {
		t.Errorf("the canceled download left a file behind")
	}

	f.call("download_configure", map[string]any{"mode": "deny"})
	f.eval(`location.href = "/fast?denied"; 0`)
	time.Sleep(time.Second)
	if files() != 1 {
		t.Errorf("mode=deny still saved a file")
	}
}

func TestMCP_ScreenshotRegions(t *testing.T) {
	f, _ := newToolsFixture(t)
	var vw, vh, pageW int // pageW excludes the scrollbar.
	if _, err := fmt.Sscan(f.eval(`innerWidth + " " + innerHeight + " " + document.documentElement.clientWidth`), &vw, &vh, &pageW); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		args map[string]any
		w, h int
	}{
		"full page": {map[string]any{"full_page": true}, pageW, 3000},
		"element":   {map[string]any{"selector": "#b"}, 100, 50},
		"clip":      {map[string]any{"clip": map[string]any{"x": 10, "y": 10, "width": 60, "height": 40}}, 60, 40},
		"percent":   {map[string]any{"clip": map[string]any{"x": 0, "y": 0, "width": 50, "height": 50, "coord_unit": "percent"}}, vw / 2, vh / 2},
	} {
		t.Run(name, func(t *testing.T) {
			c.args["format"], c.args["return_mode"] = "png", "file"
			f.t = t
			path, _ := f.call("screenshot", c.args)["file_path"].(string)
			img, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = os.Remove(path) }()
			w, h, err := media.ImageDimensions(img)
			if err != nil {
				t.Fatal(err)
			}
			if diff := max(w-c.w, c.w-w, h-c.h, c.h-h); diff > 1 {
				t.Errorf("%dx%d, want %dx%d", w, h, c.w, c.h)
			}
		})
	}
}

// readWebSocket returns the first binary message of a stream.
func readWebSocket(t *testing.T, ctx context.Context, url string) []byte {
	t.Helper()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, strings.Replace(url, "ws://", "http://", 1), nil)
	req.Header.Set("Connection", "Upgrade")
	req.Header.Set("Upgrade", "websocket")
	req.Header.Set("Sec-WebSocket-Version", "13")
	req.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusSwitchingProtocols || resp.Header.Get("Sec-WebSocket-Accept") != "s3pPLMBiTxaQ9kYGzzhZRbK+xOo=" {
		t.Fatalf("no WebSocket at %s: %s %v", url, resp.Status, resp.Header)
	}
	head := make([]byte, 2)
	if _, err := io.ReadFull(resp.Body, head); err != nil {
		t.Fatal(err)
	}
	if head[0] != 0x82 {
		t.Fatalf("first byte %#x, want a final binary frame", head[0])
	}
	size := uint64(head[1])
	if size >= 126 {
		ext := make([]byte, 8)
		if size == 126 {
			_, err = io.ReadFull(resp.Body, ext[6:])
		} else {
			_, err = io.ReadFull(resp.Body, ext)
		}
		if err != nil {
			t.Fatal(err)
		}
		size = binary.BigEndian.Uint64(ext)
	}
	payload := make([]byte, size)
	if _, err := io.ReadFull(resp.Body, payload); err != nil {
		t.Fatal(err)
	}
	return payload
}

func TestMCP_StreamTransports(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	f := &promptsFixture{t: t, ctx: ctx, c: newInitializedMCPClient(t, ctx, inst, "agent-streams", "task-1")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, f.c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/media"}, &tab)
	f.tabID = tab.ID
	f.call("mouse_click", map[string]any{"selector": "#tone-440"})

	video := f.call("stream_video_start", map[string]any{"codec": "mjpeg"})
	if frame := readWebSocket(t, ctx, video["ws_url"].(string)); !bytes.HasPrefix(frame, []byte{0xFF, 0xD8}) {
		t.Errorf("video frame is not a JPEG: % x", frame[:min(8, len(frame))])
	}
	f.call("stream_video_stop", nil)

	for _, format := range []string{"wav", "pcm16"} {
		audio := f.call("stream_audio_start", map[string]any{"format": format})
		resp, err := http.Get(audio["http_url"].(string))
		if err != nil {
			t.Fatal(err)
		}
		// Half a second of 48 kHz stereo after the header.
		wav := make([]byte, 44+48000*2)
		_, err = io.ReadFull(resp.Body, wav)
		_ = resp.Body.Close()
		if err != nil || resp.StatusCode != http.StatusOK || !bytes.HasPrefix(wav, []byte("RIFF")) {
			t.Fatalf("%s stream: %s %v % x", format, resp.Status, err, wav[:44])
		}
		samples, rate := media.PCM16MonoFromWAV(wav)
		if a, b := media.GoertzelMagnitude(samples, float64(rate), 440), media.GoertzelMagnitude(samples, float64(rate), 880); a < 0.05 || a < 3*b {
			t.Errorf("%s stream: no 440 Hz tone (440: %.4f, 880: %.4f)", format, a, b)
		}
		if chunk := readWebSocket(t, ctx, audio["ws_url"].(string)); len(chunk) == 0 || len(chunk)%4 != 0 {
			t.Errorf("%s WebSocket sent %d bytes, want whole stereo samples", format, len(chunk))
		}
		f.call("stream_audio_stop", map[string]any{"stream_id": audio["stream_id"]})
	}
}
