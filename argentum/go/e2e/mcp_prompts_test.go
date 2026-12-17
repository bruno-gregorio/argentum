package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/mcp"
)

const promptsPage = `<!doctype html><title>prompts</title>
<input id="text"><button id="go">go</button><script>
window.out = "";
window.clickCtrl = null;
const run = fn => { window.out = ""; fn().then(v => window.out = String(v), e => window.out = e.name); };
const go = document.getElementById("go");
go.onclick = e => { window.clickCtrl = e.ctrlKey; if (window.next) run(window.next); };
</script>`

type promptsFixture struct {
	t     *testing.T
	ctx   context.Context
	c     *mcp.Client
	tabID string
}

func (f *promptsFixture) eval(expr string) string {
	f.t.Helper()
	var res struct {
		Value any `json:"value"`
	}
	mustCallToolJSON(f.t, f.ctx, f.c, "eval_js", map[string]any{"tab_id": f.tabID, "world": "page", "expression": expr}, &res)
	return fmt.Sprint(res.Value)
}

func (f *promptsFixture) waitEval(expr, want string) {
	f.t.Helper()
	var got string
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		res, err := f.c.CallTool(f.ctx, "eval_js", map[string]any{"tab_id": f.tabID, "world": "page", "expression": expr})
		if err != nil || len(res.Content) == 0 {
			continue // The page may be reloading.
		}
		var v struct {
			Value any `json:"value"`
		}
		_ = json.Unmarshal([]byte(res.Content[0].Text), &v)
		if got = fmt.Sprint(v.Value); got == want {
			return
		}
	}
	f.t.Fatalf("%s = %q, want %q", expr, got, want)
}

func (f *promptsFixture) waitPending(kind string, pending bool) {
	f.t.Helper()
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		contents, err := f.c.ReadResource(f.ctx, "argentum://events/pending")
		if err == nil && len(contents) > 0 && strings.Contains(contents[0].Text, kind) == pending {
			return
		}
	}
	f.t.Fatalf("pending events: want %s present=%v", kind, pending)
}

// pick runs a picker expression from a real click, as the API demands a user gesture.
func (f *promptsFixture) pick(js string) {
	f.t.Helper()
	f.eval(`window.next = ` + js + `; 0`)
	mustCallToolJSON(f.t, f.ctx, f.c, "mouse_click", map[string]any{"tab_id": f.tabID, "selector": "#go"}, nil)
	f.waitPending("file_chooser.opened", true)
}

func newPromptsFixture(t *testing.T, allowDir string) (*promptsFixture, string) {
	t.Helper()
	mux := http.NewServeMux()
	mux.Handle("/", detectserver.NewHandler())
	mux.HandleFunc("/prompts", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(promptsPage))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		WaitForMCP: true,
		Headless:   true,
		ExtraArgs:  []string{"--mcp-allow-upload-dir=" + allowDir},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)
	f := &promptsFixture{t: t, ctx: ctx, c: newInitializedMCPClient(t, ctx, inst, "agent-prompts", "task-1")}
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, f.c, "tab_create", map[string]any{"url": srv.URL + "/prompts"}, &tab)
	f.tabID = tab.ID
	mustCallToolJSON(t, ctx, f.c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#go"}, nil)
	return f, srv.URL
}

func TestMCP_KeyPressTypesAnyCharacter(t *testing.T) {
	f, _ := newPromptsFixture(t, t.TempDir())
	const want = "aB3" + `!@#$%^&*()_+{}|:"<>?~-=[]\;',./` + "` éçã€日😀"
	mustCallToolJSON(t, f.ctx, f.c, "mouse_click", map[string]any{"tab_id": f.tabID, "selector": "#text"}, nil)
	for _, ch := range want {
		mustCallToolJSON(t, f.ctx, f.c, "key_press", map[string]any{"tab_id": f.tabID, "key": string(ch)}, nil)
	}
	f.waitEval(`document.getElementById("text").value`, want)

	mustCallToolJSON(t, f.ctx, f.c, "key_press", map[string]any{"tab_id": f.tabID, "key": "a", "modifiers": []string{"ctrl"}}, nil)
	mustCallToolJSON(t, f.ctx, f.c, "key_press", map[string]any{"tab_id": f.tabID, "key": "x", "modifiers": []string{"shift"}}, nil)
	f.waitEval(`document.getElementById("text").value`, "X")

	mustCallToolJSON(t, f.ctx, f.c, "key_press", map[string]any{"tab_id": f.tabID, "key": "a", "modifiers": []string{"ctrl"}}, nil)
	mustCallToolJSON(t, f.ctx, f.c, "mouse_click", map[string]any{"tab_id": f.tabID, "selector": "#go"}, nil)
	f.waitEval(`window.clickCtrl`, "false")

	if _, err := f.c.CallTool(f.ctx, "key_press", map[string]any{"tab_id": f.tabID, "key": "Entr"}); err == nil {
		t.Fatal("key_press accepted an unknown key name")
	}
}

func TestMCP_HTTPLoginPrompt(t *testing.T) {
	f, base := newPromptsFixture(t, t.TempDir())
	authURL := base + "/api/mcp/auth"

	// A request made by the page waits for the answer.
	f.eval(`run(() => fetch("/api/mcp/auth").then(r => r.status)); 0`)
	f.waitPending("auth.required", true)
	mustCallToolJSON(t, f.ctx, f.c, "auth_respond", map[string]any{"action": "CancelAuth"}, nil)
	f.waitEval(`window.out`, "401")
	f.waitPending("auth.required", false)

	var nav struct {
		AuthRequired bool   `json:"auth_required"`
		AuthID       string `json:"auth_id"`
		Realm        string `json:"realm"`
	}
	mustCallToolJSON(t, f.ctx, f.c, "navigate", map[string]any{"tab_id": f.tabID, "url": authURL}, &nav)
	if !nav.AuthRequired || nav.AuthID == "" || nav.Realm != "ArgentumTest" {
		t.Fatalf("navigate = %+v, want a login prompt for ArgentumTest", nav)
	}

	// Wrong credentials ask again.
	mustCallToolJSON(t, f.ctx, f.c, "auth_respond", map[string]any{"auth_id": nav.AuthID, "username": "argentum", "password": "nope"}, nil)
	f.waitPending("auth.required", true)
	mustCallToolJSON(t, f.ctx, f.c, "auth_respond", map[string]any{"username": "argentum", "password": "silver107"}, nil)
	f.waitEval(`document.getElementById("auth-ok")?.textContent`, "authenticated")
	f.waitPending("auth.required", false)
}

func TestMCP_FileSystemAccessPickers(t *testing.T) {
	dir := t.TempDir()
	one, two := filepath.Join(dir, "one.txt"), filepath.Join(dir, "two.txt")
	for path, content := range map[string]string{one: "first", two: "second"} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	f, base := newPromptsFixture(t, dir)
	respond := func(args map[string]any) {
		t.Helper()
		args["tab_id"] = f.tabID
		mustCallToolJSON(t, f.ctx, f.c, "file_chooser_respond", args, nil)
	}

	f.pick(`async () => { const [h] = await showOpenFilePicker(); return h.name + ":" + await (await h.getFile()).text(); }`)
	if _, err := f.c.CallTool(f.ctx, "file_chooser_respond", map[string]any{"tab_id": f.tabID, "paths": []string{one, two}}); err == nil {
		t.Fatal("a single-file picker accepted two paths")
	}
	if _, err := f.c.CallTool(f.ctx, "file_chooser_respond", map[string]any{"tab_id": f.tabID, "paths": []string{"/etc/hostname"}}); err == nil {
		t.Fatal("a picker accepted a path outside --mcp-allow-upload-dir")
	}
	respond(map[string]any{"paths": []string{one}}) // Rejected answers leave the picker open.
	f.waitEval(`window.out`, "one.txt:first")

	f.pick(`async () => (await showOpenFilePicker({multiple: true})).map(h => h.name).join()`)
	respond(map[string]any{"paths": []string{one, two}})
	f.waitEval(`window.out`, "one.txt,two.txt")

	f.pick(`async () => { const h = await showSaveFilePicker({suggestedName: "new.txt"}); const w = await h.createWritable(); await w.write("saved"); await w.close(); return h.name; }`)
	respond(map[string]any{"paths": []string{filepath.Join(dir, "saved.txt")}})
	f.waitEval(`window.out`, "saved.txt")
	if got, err := os.ReadFile(filepath.Join(dir, "saved.txt")); err != nil || string(got) != "saved" {
		t.Fatalf("saved file = %q, %v", got, err)
	}

	f.pick(`async () => { const d = await showDirectoryPicker(); const names = []; for await (const n of d.keys()) names.push(n); return names.sort().join(); }`)
	respond(map[string]any{"paths": []string{dir}})
	permit := func(setting string) {
		t.Helper()
		f.waitPending("permission.requested", true)
		mustCallToolJSON(t, f.ctx, f.c, "permission_respond", map[string]any{"permission": "file-system", "setting": setting}, nil)
	}
	permit("granted") // Chrome confirms folder access after the picker.
	f.waitEval(`window.out`, "one.txt,saved.txt,two.txt")

	// Chrome only asks for write access after a recent click, so saving is its own click.
	overwrite := func(path, setting, want string) {
		t.Helper()
		f.pick(`async () => { [window.file] = await showOpenFilePicker(); return "opened"; }`)
		respond(map[string]any{"paths": []string{path}})
		f.waitEval(`window.out`, "opened")
		f.eval(`window.next = async () => { const w = await file.createWritable(); await w.write("changed"); await w.close(); return "done"; }; 0`)
		mustCallToolJSON(t, f.ctx, f.c, "mouse_click", map[string]any{"tab_id": f.tabID, "selector": "#go"}, nil)
		permit(setting)
		f.waitEval(`window.out`, want)
	}
	overwrite(one, "denied", "NotAllowedError")
	overwrite(two, "granted", "done")
	for path, want := range map[string]string{one: "first", two: "changed"} {
		if got, err := os.ReadFile(path); err != nil || string(got) != want {
			t.Fatalf("%s = %q, %v; want %q", path, got, err, want)
		}
	}

	f.pick(`() => showOpenFilePicker()`)
	respond(map[string]any{"cancel": true})
	f.waitEval(`window.out`, "AbortError")

	// Leaving the page closes its picker.
	f.pick(`() => showOpenFilePicker()`)
	mustCallToolJSON(t, f.ctx, f.c, "navigate", map[string]any{"tab_id": f.tabID, "url": base + "/sites/mcp/dialogs"}, nil)
	f.waitPending("file_chooser.opened", false)
}
