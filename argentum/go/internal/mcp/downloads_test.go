package mcp

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
)

func TestDownloadSettingsPerAgent(t *testing.T) {
	shared, own := t.TempDir(), filepath.Join(t.TempDir(), "new")
	srv := NewServer(ServerConfig{DOMMirrorDir: t.TempDir(), DownloadDir: shared})
	t.Cleanup(srv.Close)
	set := func(agent, mode, dir string) {
		t.Helper()
		if _, err := srv.configureDownloads(agent, mode, dir); err != nil {
			t.Fatal(err)
		}
	}
	check := func(agent string, mode events.DownloadMode, dir string) {
		t.Helper()
		if got := srv.events.DownloadSettings(agent); got.Mode != mode || got.Dir != dir {
			t.Errorf("%s's settings = %+v, want %s in %s", agent, got, mode, dir)
		}
	}
	set("a", "allow", own)
	check("a", events.DownloadAllow, own)
	check("b", events.DownloadAllowAndName, shared)
	set("", "deny", "") // An admin's call.
	check("a", events.DownloadAllow, own)
	check("b", events.DownloadDeny, shared)
	set("a", "default", "")
	check("a", events.DownloadDeny, shared)
	set("", "default", "")
	check("a", events.DownloadAllowAndName, shared)
	for _, args := range [][2]string{{"sometimes", ""}, {"default", own}} {
		if _, err := srv.configureDownloads("a", args[0], args[1]); err == nil {
			t.Errorf("configureDownloads(%q, %q) was not refused", args[0], args[1])
		}
	}
}

func TestDownloadsStayInTheAgentsDirectory(t *testing.T) {
	shared, own := t.TempDir(), t.TempDir()
	srv := NewServer(ServerConfig{DOMMirrorDir: t.TempDir(), DownloadDir: shared})
	t.Cleanup(srv.Close)
	if err := os.WriteFile(filepath.Join(own, "taken.txt"), []byte("old"), 0o600); err != nil {
		t.Fatal(err)
	}
	for guid, c := range map[string]struct{ suggested, want string }{
		"g1": {"../../escape.txt", "escape.txt"},
		"g2": {"..", "g2"},
		"g3": {"", "g3"},
		"g4": {"taken.txt", "taken (1).txt"},
	} {
		src := filepath.Join(shared, guid)
		if err := os.WriteFile(src, []byte(guid), 0o600); err != nil {
			t.Fatal(err)
		}
		srv.events.UpsertDownload(events.DownloadRecord{
			ID: guid, GUID: guid, AgentID: "a", SuggestedFilename: c.suggested, State: "inProgress",
			Settings: events.DownloadSettings{Mode: events.DownloadAllow, Dir: own},
		})
		srv.finishDownload(events.DownloadRecord{ID: guid, GUID: guid, State: "completed"}, src)
		rec, _ := srv.events.GetDownload(guid)
		data, err := os.ReadFile(filepath.Join(own, c.want))
		if rec.SavePath != filepath.Join(own, c.want) || string(data) != guid {
			t.Errorf("%q was saved as %s (%v)", c.suggested, rec.SavePath, err)
		}
	}
}

func TestDownloadOwnerFollowsOpeners(t *testing.T) {
	srv := NewServer(ServerConfig{DOMMirrorDir: t.TempDir(), DownloadDir: t.TempDir()})
	t.Cleanup(srv.Close)
	tab, err := srv.sessions.CreateTab(t.Context(), "a", "task", "")
	if err != nil {
		t.Fatal(err)
	}
	created := func(info string) { srv.trackOpener(json.RawMessage(`{"targetInfo":` + info + `}`)) }
	created(`{"targetId":"popup","openerId":"` + tab.TargetID + `"}`)
	created(`{"targetId":"nested","openerId":"popup"}`)
	created(`{"targetId":"loop","openerId":"loop"}`)
	created(`{"targetId":"unrelated"}`)
	for frame, want := range map[string]bool{"popup": true, "nested": true, "loop": false, "unrelated": false} {
		if got, ok := srv.downloadOwner(frame); ok != want || ok && got.ID != tab.ID {
			t.Errorf("downloadOwner(%s) = %v, %v", frame, got, ok)
		}
	}
	srv.forgetOpener(json.RawMessage(`{"targetId":"popup"}`))
	if _, ok := srv.downloadOwner("popup"); ok {
		t.Error("a closed page still has an opener")
	}
}
