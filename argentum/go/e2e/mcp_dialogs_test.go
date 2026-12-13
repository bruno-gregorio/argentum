package e2e

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

func TestMCP_JSModalsPushPullAndAutoPolicies(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-dlg", "task-1")
	if err := c.SubscribeListen(ctx, []string{"argentum://events/pending"}); err != nil {
		t.Fatalf("SubscribeListen: %v", err)
	}

	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/dialogs"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#btn-prompt"}, nil)

	// 1) Prompt dialog -> push notification + dialog_handle with custom prompt_text.
	go func() {
		_, _ = c.CallTool(ctx, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#btn-prompt"})
	}()

	gotDialogEvent := false
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !gotDialogEvent {
		select {
		case n := <-c.Notifications():
			if n.Method == "notifications/argentum/event" {
				gotDialogEvent = true
			}
		case <-time.After(100 * time.Millisecond):
			// Also check pull fallback resource.
			contents, err := c.ReadResource(ctx, "argentum://events/pending")
			if err == nil && len(contents) > 0 && strings.Contains(contents[0].Text, "dialog.opened") {
				gotDialogEvent = true
			}
		}
	}
	if !gotDialogEvent {
		t.Fatal("timed out waiting for dialog.opened event")
	}

	mustCallToolJSON(t, ctx, c, "dialog_handle", map[string]any{
		"tab_id":      tab.ID,
		"accept":      true,
		"prompt_text": "argentum-silver",
	}, nil)

	var promptRes struct {
		Value string `json:"value"`
	}
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{"tab_id": tab.ID, "world": "page", "expression": `window.__MCP_DIALOGS__.promptResult`}, &promptRes)
	if promptRes.Value != "argentum-silver" {
		t.Fatalf("promptResult = %q, want 'argentum-silver'", promptRes.Value)
	}

	// 2) Auto-accept dialog policy.
	mustCallToolJSON(t, ctx, c, "dialog_configure", map[string]any{"policy": "auto_accept"}, nil)
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#btn-confirm"}, nil)
	var confirmRes struct {
		Value bool `json:"value"`
	}
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{"tab_id": tab.ID, "world": "page", "expression": `window.__MCP_DIALOGS__.confirmResult`}, &confirmRes)
	if !confirmRes.Value {
		t.Fatal("expected confirmResult == true under auto_accept policy")
	}
}

func TestMCP_FileUploadChooserSandboxAndDownload(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	allowedDir := t.TempDir()
	outsideDir := t.TempDir()
	dlDir := t.TempDir()

	payload := []byte("argentum-upload-integrity-check")
	sum := sha256.Sum256(payload)
	wantSHA := hex.EncodeToString(sum[:])

	uploadFile := filepath.Join(allowedDir, "good.bin")
	if err := os.WriteFile(uploadFile, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	badFile := filepath.Join(outsideDir, "bad.bin")
	if err := os.WriteFile(badFile, []byte("blocked"), 0o600); err != nil {
		t.Fatal(err)
	}

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort: 0,
		Caps:    "all",
		ExtraArgs: []string{
			"--mcp-allow-upload-dir=" + allowedDir,
			"--mcp-download-dir=" + dlDir,
		},
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-xfer", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/dialogs"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#file-input"}, nil)

	// 1) Sandbox blocks outsideDir.
	if _, err := c.CallTool(ctx, "element_upload_files", map[string]any{
		"tab_id":   tab.ID,
		"selector": "#file-input",
		"paths":    []string{badFile},
	}); err == nil {
		t.Fatal("expected element_upload_files to reject path outside --mcp-allow-upload-dir")
	}

	// 2) File chooser interception + upload SHA-256 verification.
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#file-input"}, nil)
	deadline := time.Now().Add(5 * time.Second)
	chooserReady := false
	for time.Now().Before(deadline) {
		contents, err := c.ReadResource(ctx, "argentum://events/pending")
		if err == nil && len(contents) > 0 && strings.Contains(contents[0].Text, "file_chooser.opened") {
			chooserReady = true
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !chooserReady {
		t.Fatal("expected file_chooser.opened in pending events")
	}
	mustCallToolJSON(t, ctx, c, "file_chooser_respond", map[string]any{
		"tab_id": tab.ID,
		"paths":  []string{uploadFile},
	}, nil)
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#btn-upload"}, nil)

	var upRes struct {
		Value struct {
			Files []struct {
				Name   string `json:"name"`
				SHA256 string `json:"sha256"`
			} `json:"files"`
		} `json:"value"`
	}
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{"tab_id": tab.ID, "world": "page", "expression": `window.__MCP_DIALOGS__.uploadResponse`}, &upRes)
		if len(upRes.Value.Files) == 1 {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if len(upRes.Value.Files) != 1 || upRes.Value.Files[0].SHA256 != wantSHA {
		t.Fatalf("upload SHA mismatch: got %+v, want %s", upRes.Value, wantSHA)
	}

	// 3) Download lifecycle + save_as_filename.
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#dl-link"}, nil)
	var dlList struct {
		Downloads []struct {
			ID    string `json:"id"`
			State string `json:"state"`
		} `json:"downloads"`
	}
	var completedID string
	deadline = time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && completedID == "" {
		mustCallToolJSON(t, ctx, c, "download_list", nil, &dlList)
		for _, d := range dlList.Downloads {
			if d.State == "completed" {
				completedID = d.ID
				break
			}
		}
		if completedID == "" {
			time.Sleep(50 * time.Millisecond)
		}
	}
	if completedID == "" {
		t.Fatalf("download did not complete; list=%+v", dlList)
	}
	var saved struct {
		SavePath string `json:"save_path"`
	}
	mustCallToolJSON(t, ctx, c, "download_action", map[string]any{
		"download_id":      completedID,
		"action":           "save_as",
		"save_as_filename": "verified-download.bin",
	}, &saved)
	data, err := os.ReadFile(saved.SavePath)
	if err != nil || !strings.Contains(string(data), "ARGENTUM_MCP_HERMETIC_DOWNLOAD_PAYLOAD_V1") {
		t.Fatalf("unexpected downloaded file at %q: err=%v data=%q", saved.SavePath, err, string(data))
	}
}
