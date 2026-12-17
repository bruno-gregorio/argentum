package events

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBrokerScopePushPullAndResolve(t *testing.T) {
	b := NewBroker(DefaultPolicyConfig())

	chA, unsubA := b.Subscribe("agent-a", "task-1", 8)
	defer unsubA()
	chB, unsubB := b.Subscribe("agent-b", "task-1", 8)
	defer unsubB()

	ev := b.Publish(Event{
		Kind:       KindDialogOpened,
		AgentID:    "agent-a",
		SessionKey: "task-1",
		TabID:      "tab-1",
		Pending:    true,
		Data:       map[string]any{"type": "alert", "message": "hello"},
	})

	select {
	case got := <-chA:
		if got.ID != ev.ID || !got.Pending {
			t.Fatalf("unexpected event on agent-a: %+v", got)
		}
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for agent-a push event")
	}

	select {
	case unexpected := <-chB:
		t.Fatalf("agent-b should not receive agent-a event, got %+v", unexpected)
	default:
	}

	if len(b.Pending("agent-a", "task-1")) != 1 {
		t.Fatalf("expected 1 pending event for agent-a")
	}
	if len(b.Pending("agent-b", "task-1")) != 0 {
		t.Fatalf("expected 0 pending events for agent-b")
	}

	if _, ok := b.Resolve(ev.ID); !ok {
		t.Fatal("Resolve returned false")
	}
	if len(b.Pending("agent-a", "task-1")) != 0 {
		t.Fatalf("expected 0 pending events after resolve")
	}
}

func TestValidateUploadPathsSandbox(t *testing.T) {
	allowedDir := t.TempDir()
	outsideDir := t.TempDir()

	okFile := filepath.Join(allowedDir, "upload.txt")
	if err := os.WriteFile(okFile, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	badFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(badFile, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	symlinkEscape := filepath.Join(allowedDir, "escape.txt")
	if err := os.Symlink(badFile, symlinkEscape); err != nil {
		t.Fatal(err)
	}

	resolved, err := ValidateUploadPaths([]string{allowedDir}, []string{okFile})
	if err != nil || len(resolved) != 1 {
		t.Fatalf("expected okFile allowed, got %v, %v", resolved, err)
	}

	if _, err := ValidateUploadPaths([]string{allowedDir}, []string{badFile}); err == nil {
		t.Fatal("expected outside file to be rejected")
	}
	if _, err := ValidateUploadPaths([]string{allowedDir}, []string{symlinkEscape}); err == nil {
		t.Fatal("expected symlink escape outside allowedDir to be rejected")
	}
}

func TestValidateSavePathsSandbox(t *testing.T) {
	allowed, outside := t.TempDir(), t.TempDir()
	secret := filepath.Join(outside, "secret")
	if err := os.WriteFile(secret, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(allowed, "link")
	if err := os.Symlink(secret, link); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
	if _, err := ValidateSavePaths([]string{allowed}, []string{filepath.Join(allowed, "new.txt")}); err != nil {
		t.Errorf("new file in an allowed dir: %v", err)
	}
	for _, p := range []string{"", link, filepath.Join(outside, "new.txt"), filepath.Join(allowed, "..", "x"), filepath.Join(allowed, "missing", "x")} {
		if got, err := ValidateSavePaths([]string{allowed}, []string{p}); err == nil {
			t.Errorf("ValidateSavePaths(%q) = %v, want an error", p, got)
		}
	}
}
