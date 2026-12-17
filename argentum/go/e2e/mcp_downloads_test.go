package e2e

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

type downloadRecord struct {
	ID       string `json:"id"`
	AgentID  string `json:"agent_id"`
	URL      string `json:"url"`
	State    string `json:"state"`
	SavePath string `json:"save_path"`
}

// waitDownload waits until the agent lists a download of url in the given state.
func (f *promptsFixture) waitDownload(url, state string) downloadRecord {
	f.t.Helper()
	var list struct {
		Downloads []downloadRecord `json:"downloads"`
	}
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		mustCallToolJSON(f.t, f.ctx, f.c, "download_list", nil, &list)
		for _, d := range list.Downloads {
			if strings.HasSuffix(d.URL, url) && d.State == state {
				return d
			}
		}
	}
	f.t.Fatalf("no %s download of %s in %+v", state, url, list.Downloads)
	return downloadRecord{}
}

func TestMCP_DownloadsArePerAgent(t *testing.T) {
	url := serveTools(t)
	shared := t.TempDir()
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		WaitForMCP: true, Headless: true, ExtraArgs: []string{"--mcp-download-dir=" + shared},
	})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	// "first" and "guest" share the main profile. "second" has its own BrowserContext.
	first := openTab(t, ctx, inst, "agent-first", url+"/")
	second := openTab(t, ctx, inst, "agent-second", url+"/")
	guestClient := newInitializedMCPClient(t, ctx, inst, "agent-guest", "task-1")
	mustCallToolJSON(t, ctx, guestClient, "session_create", map[string]any{"isolated": false}, nil)
	guest := openTab(t, ctx, inst, "agent-guest", url+"/")
	agents := map[string]*promptsFixture{"first": first, "second": second, "guest": guest}
	dirs := map[string]string{"first": t.TempDir(), "second": t.TempDir(), "guest": t.TempDir()}
	files := func(dir string) string {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		names := []string{}
		for _, e := range entries {
			names = append(names, e.Name())
		}
		sort.Strings(names)
		return strings.Join(names, " ")
	}
	eachAgent := func(t *testing.T, fn func(t *testing.T, name string, f *promptsFixture)) {
		for _, name := range []string{"first", "second", "guest"} {
			t.Run(name, func(t *testing.T) {
				agents[name].t = t
				fn(t, name, agents[name])
			})
		}
	}

	t.Run("server directory", func(t *testing.T) {
		first.t = t
		first.eval(`location.href = "/fast?server"; 0`)
		d := first.waitDownload("/fast?server", "completed")
		if filepath.Dir(d.SavePath) != shared || files(shared) != filepath.Base(d.SavePath) {
			t.Errorf("save_path = %s, files = %s", d.SavePath, files(shared))
		}
		_ = os.Remove(d.SavePath)
	})

	t.Run("directory", func(t *testing.T) {
		for name, f := range agents {
			f.t = t
			f.call("download_configure", map[string]any{"mode": "allow", "dir": dirs[name]})
		}
		eachAgent(t, func(t *testing.T, name string, f *promptsFixture) {
			for _, want := range []string{"fast.bin", "fast (1).bin"} {
				f.eval(`location.href = "/fast?` + want + `"; 0`)
				d := f.waitDownload(strings.ReplaceAll("/fast?"+want, " ", "%20"), "completed")
				if d.SavePath != filepath.Join(dirs[name], want) || d.AgentID != "agent-"+name {
					t.Errorf("download = %+v, want %s in %s", d, want, dirs[name])
				}
			}
			if got := files(dirs[name]); got != "fast (1).bin fast.bin" {
				t.Errorf("files = %q", got)
			}
		})
		if got := files(shared); got != "" {
			t.Errorf("the server's directory kept %q", got)
		}
	})

	// A page that a link opens is nobody's tab, but the download belongs to the agent that opened it.
	t.Run("new window", func(t *testing.T) {
		eachAgent(t, func(t *testing.T, name string, f *promptsFixture) {
			f.eval(`document.body.insertAdjacentHTML("beforeend", '<a id="dl" target="_blank" href="/fast?blank-` + name + `" style="position:absolute;left:300px;top:100px">dl</a>'); 0`)
			f.call("mouse_click", map[string]any{"selector": "#dl"})
			if d := f.waitDownload("/fast?blank-"+name, "completed"); filepath.Dir(d.SavePath) != dirs[name] {
				t.Errorf("save_path = %s, want it in %s", d.SavePath, dirs[name])
			}
		})
	})

	t.Run("cancel", func(t *testing.T) {
		eachAgent(t, func(t *testing.T, name string, f *promptsFixture) {
			f.eval(`location.href = "/slow?` + name + `"; 0`)
			d := f.waitDownload("/slow?"+name, "inProgress")
			for other, o := range agents {
				if other != name {
					o.t = t
					o.refused("download_action", map[string]any{"download_id": d.ID, "action": "cancel"})
				}
			}
			if files(shared) == "" {
				t.Error("the unfinished file is not in the server's directory")
			}
			f.call("download_action", map[string]any{"download_id": d.ID, "action": "cancel"})
			f.waitDownload("/slow?"+name, "canceled")
			for deadline := time.Now().Add(5 * time.Second); files(shared) != ""; time.Sleep(50 * time.Millisecond) {
				if time.Now().After(deadline) {
					t.Fatalf("the download was not canceled: %s", files(shared))
				}
			}
		})
	})

	t.Run("deny", func(t *testing.T) {
		for denier, f := range agents {
			f.t = t
			f.call("download_configure", map[string]any{"mode": "deny"})
			before := files(dirs[denier])
			for name, o := range agents {
				o.t = t
				state := "completed"
				if name == denier {
					state = "canceled"
				}
				o.eval(`location.href = "/fast?` + denier + "-denies-" + name + `"; 0`)
				o.waitDownload("/fast?"+denier+"-denies-"+name, state)
			}
			if got := files(dirs[denier]); got != before {
				t.Errorf("%s saved a denied file: %s", denier, got)
			}
			// "default" goes back to the server's settings.
			out := f.call("download_configure", map[string]any{"mode": "default"})
			if out["dir"] != shared || out["mode"] != "allowAndName" {
				t.Errorf("default settings = %v", out)
			}
		}
		first.refused("download_configure", map[string]any{"mode": "sometimes"})
	})
}
