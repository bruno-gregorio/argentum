package e2e

import (
	"bytes"
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// iframePage is the content of every test iframe; %[1]s is its name.
const iframePage = `<!doctype html><body style="margin:0">
<button id="btn-%[1]s" onclick="this.textContent='clicked-%[1]s'">go</button>
<input id="txt-%[1]s"><input id="file-%[1]s" type="file">
<button id="pick-%[1]s" onclick="document.getElementById('file-%[1]s').click()">pick</button>
<button id="alert-%[1]s" onclick="alert('hi from %[1]s')">alert</button>
<button id="fetch-%[1]s" onclick="fetch('/data/%[1]s')">fetch</button>
<a id="dl-%[1]s" href="/download/%[1]s" download>dl</a>
<p>needle-%[1]s</p><script>window.pageVar = "var-%[1]s"</script>`

// Iframes from other sites, and sandboxed ones, run in their own processes. Every tool must reach
// them as it reaches the page itself.
func TestMCP_Iframes(t *testing.T) {
	var server *httptest.Server
	other := func() string { return strings.Replace(server.URL, "127.0.0.1", "localhost", 1) }
	server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		kind, name, _ := strings.Cut(strings.TrimPrefix(r.URL.Path, "/"), "/")
		switch kind {
		case "download":
			w.Header().Set("Content-Disposition", "attachment; filename="+name+".txt")
			_, _ = io.WriteString(w, name)
		case "data":
			_, _ = io.WriteString(w, "body-"+name)
		case "frame":
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, iframePage, name)
			if name == "cross" { // Back on the page's site, inside another one.
				_, _ = fmt.Fprintf(w, `<iframe id="deep" width="500" height="90" src="%s/frame/deep"></iframe>`, server.URL)
			}
		default:
			w.Header().Set("Content-Type", "text/html")
			_, _ = fmt.Fprintf(w, `<!doctype html><body><h1>top</h1>
<iframe id="same" width="600" height="90" src="/frame/same"></iframe>
<iframe id="sandboxed" sandbox="allow-scripts allow-modals allow-downloads" width="600" height="90" src="/frame/sandboxed"></iframe>
<iframe id="cross" width="600" height="220" style="margin:15px;border:7px solid;padding:3px;transform:scale(.8)" src="%s/frame/cross">fallback</iframe>`, other())
		}
	}))
	defer server.Close()
	frames := []string{"same", "sandboxed", "cross", "deep"}

	downloads := t.TempDir()
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--window-size=1200,900", "--mcp-download-dir=" + downloads}})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	f := &promptsFixture{t: t, ctx: ctx, c: newInitializedMCPClient(t, ctx, inst, "agent-iframes", "task-1")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, f.c, "tab_create", map[string]any{"url": server.URL}, &tab)
	f.tabID = tab.ID
	call := func(tool string, args map[string]any, into any) {
		t.Helper()
		args["tab_id"] = tab.ID
		mustCallToolJSON(t, ctx, f.c, tool, args, into)
	}
	inFrame := func(selector, expression, world string) any {
		t.Helper()
		var out struct {
			Value any `json:"value"`
		}
		call("eval_js", map[string]any{"frame": selector, "expression": expression, "world": world}, &out)
		return out.Value
	}
	eventually := func(what string, ok func() bool) {
		t.Helper()
		for deadline := time.Now().Add(6 * time.Second); !ok(); time.Sleep(50 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("timed out waiting for %s", what)
			}
		}
	}
	click := func(selector string) {
		t.Helper()
		call("mouse_click", map[string]any{"selector": selector}, nil)
	}

	for _, name := range frames {
		call("wait_for", map[string]any{"text": "needle-" + name}, nil)
		call("wait_for", map[string]any{"selector": "#btn-" + name}, nil)
	}

	// The XML mirror nests each document directly in its <iframe>.
	var mirror struct {
		Path string `json:"path"`
	}
	call("dom_mirror", map[string]any{"live": true}, &mirror)
	readMirror := func() string {
		data, err := os.ReadFile(mirror.Path)
		if err != nil {
			t.Fatal(err)
		}
		return string(data)
	}
	text := readMirror()
	paths := iframePaths(t, text)
	for name, want := range map[string]string{
		"same":      "html/body/iframe#same/html/body",
		"sandboxed": "html/body/iframe#sandboxed/html/body",
		"cross":     "html/body/iframe#cross/html/body",
		"deep":      "html/body/iframe#cross/html/body/iframe#deep/html/body",
	} {
		if paths["btn-"+name] != want {
			t.Errorf("%s button is at %q, want %q", name, paths["btn-"+name], want)
		}
	}
	if strings.Contains(text, "fallback") || strings.Contains(text, "ag-content-document") {
		t.Errorf("unexpected content in the mirror:\n%s", text)
	}

	// Refs from the mirror work in every frame, including through the scaled one.
	for _, name := range frames {
		ref := regexp.MustCompile(`<button data-ag-ref="(d\d+)" id="btn-` + name + `"`).FindStringSubmatch(text)
		if ref == nil {
			t.Fatalf("no ref for %s in:\n%s", name, text)
		}
		call("mouse_click", map[string]any{"ref": ref[1]}, nil)
		call("wait_for", map[string]any{"text": "clicked-" + name}, nil)
	}
	// A live mirror follows changes inside iframes.
	for _, name := range frames {
		eventually("live mirror of "+name, func() bool { return strings.Contains(readMirror(), ">clicked-"+name+"<") })
	}

	// So do refs from a snapshot, which indents each iframe's content.
	var snap struct {
		Snapshot string `json:"snapshot"`
	}
	call("page_snapshot", map[string]any{}, &snap)
	for name, indent := range map[string]string{"same": "  ", "sandboxed": "  ", "cross": "  ", "deep": "    "} {
		m := regexp.MustCompile(`(?m)^( *)\[(e\d+)\] button "clicked-` + name + `"`).FindStringSubmatch(snap.Snapshot)
		if m == nil || m[1] != indent {
			t.Fatalf("%s in snapshot: %q\n%s", name, m, snap.Snapshot)
		}
		call("element_box", map[string]any{"ref": m[2]}, nil)
	}

	var found struct {
		Count int `json:"count"`
	}
	call("find_in_page", map[string]any{"query": "needle-"}, &found)
	if found.Count != len(frames) {
		t.Errorf("find_in_page count = %d, want %d", found.Count, len(frames))
	}

	for _, name := range frames {
		// dom_query and element_box agree on where things are on the page.
		var query struct {
			Elements []struct {
				FrameURL string `json:"frame_url"`
				Rect     struct {
					X, Y, Width float64
				} `json:"rect"`
			} `json:"elements"`
		}
		var box struct {
			X, Y, Width float64
		}
		call("dom_query", map[string]any{"selector": "#btn-" + name}, &query)
		call("element_box", map[string]any{"selector": "#btn-" + name}, &box)
		if len(query.Elements) != 1 || !strings.HasSuffix(query.Elements[0].FrameURL, "/frame/"+name) {
			t.Fatalf("dom_query %s = %+v", name, query)
		}
		rect := query.Elements[0].Rect
		if abs(rect.X-box.X) > 1.5 || abs(rect.Y-box.Y) > 1.5 || abs(rect.Width-box.Width) > 1.5 {
			t.Errorf("%s: dom_query says %+v, element_box says %+v", name, rect, box)
		}

		// Typing goes to the focused field, wherever it is.
		click("#txt-" + name)
		for _, key := range []string{"o", "K"} {
			call("key_press", map[string]any{"key": key}, nil)
		}
		if got := inFrame("#"+name, `document.getElementById("txt-`+name+`").value`, ""); got != "oK" {
			t.Errorf("%s: typed %v", name, got)
		}

		// eval_js reaches the iframe's own variables only in the page world.
		if got := inFrame("#"+name, `window.pageVar`, "page"); got != "var-"+name {
			t.Errorf("%s: page world pageVar = %v", name, got)
		}
		if got := inFrame("#"+name, `String(window.pageVar)`, ""); got != "undefined" {
			t.Errorf("%s: isolated world pageVar = %v", name, got)
		}

		// Files, by upload and by answering the chooser.
		one, two := filepath.Join(downloads, "one-"+name), filepath.Join(downloads, "two-"+name)
		for _, path := range []string{one, two} {
			if err := os.WriteFile(path, nil, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		chosen := `document.getElementById("file-` + name + `").files[0]?.name`
		call("element_upload_files", map[string]any{"selector": "#file-" + name, "paths": []string{one}}, nil)
		if got := inFrame("#"+name, chosen, ""); got != "one-"+name {
			t.Errorf("%s: uploaded %v", name, got)
		}
		click("#pick-" + name)
		f.waitPending("file_chooser.opened", true)
		mustCallToolJSON(t, ctx, f.c, "file_chooser_respond", map[string]any{"paths": []string{two}}, nil)
		if got := inFrame("#"+name, chosen, ""); got != "two-"+name {
			t.Errorf("%s: chose %v", name, got)
		}

		if name == "cross" {
			continue // Chrome blocks dialogs from other sites' iframes.
		}
		clicked := make(chan error, 1)
		go func() { // The click returns once the dialog is answered.
			_, err := f.c.CallTool(ctx, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#alert-" + name})
			clicked <- err
		}()
		f.waitPending("dialog.opened", true)
		mustCallToolJSON(t, ctx, f.c, "dialog_handle", map[string]any{"accept": true}, nil)
		if err := <-clicked; err != nil {
			t.Fatal(err)
		}
		f.waitPending("dialog.opened", false)
	}

	// Requests and downloads are reported for the tab.
	var network struct {
		Requests []struct {
			ID  string `json:"request_id"`
			URL string `json:"url"`
		} `json:"requests"`
	}
	call("network_requests", map[string]any{}, nil)
	for _, name := range frames {
		click("#fetch-" + name)
		var id string
		eventually("request from "+name, func() bool {
			call("network_requests", map[string]any{}, &network)
			for _, r := range network.Requests {
				if strings.HasSuffix(r.URL, "/data/"+name) {
					id = r.ID
				}
			}
			return id != ""
		})
		if name != "sandboxed" { // Its opaque origin may not read the response.
			eventually("response body in "+name, func() bool {
				res, err := f.c.CallTool(ctx, "network_request_body", map[string]any{"tab_id": tab.ID, "request_id": id})
				return err == nil && !res.IsError && strings.Contains(fmt.Sprint(res), "body-"+name)
			})
		}
		click("#dl-" + name)
		eventually("download from "+name, func() bool {
			var list struct {
				Downloads []struct {
					URL   string `json:"url"`
					TabID string `json:"tab_id"`
					State string `json:"state"`
				} `json:"downloads"`
			}
			mustCallToolJSON(t, ctx, f.c, "download_list", map[string]any{}, &list)
			for _, d := range list.Downloads {
				if strings.HasSuffix(d.URL, "/download/"+name) && d.TabID == tab.ID && d.State == "completed" {
					return true
				}
			}
			return false
		})
	}

	// An iframe that moves to another site, and back, stays reachable.
	for _, site := range []string{other(), server.URL} {
		f.eval(fmt.Sprintf(`document.getElementById("same").src = %q; 0`, site+"/frame/moved"))
		call("wait_for", map[string]any{"selector": "#btn-moved"}, nil)
		click("#btn-moved")
		call("wait_for", map[string]any{"text": "clicked-moved"}, nil)
		eventually("mirror of the moved iframe", func() bool { return strings.Contains(readMirror(), ">clicked-moved<") })
		f.eval(`document.getElementById("same").src = "about:blank"; 0`)
		eventually("the iframe to empty", func() bool { return !strings.Contains(readMirror(), "btn-moved") })
	}

	// An iframe's own navigation is not the tab's.
	var tabs struct {
		Tabs []struct {
			URL string `json:"url"`
		} `json:"tabs"`
	}
	mustCallToolJSON(t, ctx, f.c, "tabs_list", map[string]any{}, &tabs)
	if len(tabs.Tabs) != 1 || strings.Contains(tabs.Tabs[0].URL, "/frame/") {
		t.Errorf("tabs = %+v", tabs)
	}
}

// iframePaths maps element IDs to the path of their parents, after checking that the XML is valid.
func iframePaths(t *testing.T, text string) map[string]string {
	t.Helper()
	out := map[string]string{}
	var path []string
	dec := xml.NewDecoder(bytes.NewReader([]byte(text)))
	for {
		tok, err := dec.Token()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("invalid XML: %v\n%s", err, text)
		}
		switch el := tok.(type) {
		case xml.StartElement:
			name := el.Name.Local
			for _, attr := range el.Attr {
				if attr.Name.Local == "id" {
					out[attr.Value] = strings.Join(path, "/")
					if name == "iframe" {
						name += "#" + attr.Value
					}
				}
			}
			path = append(path, name)
		case xml.EndElement:
			path = path[:len(path)-1]
		}
	}
}

func abs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
