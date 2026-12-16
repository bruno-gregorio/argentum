package e2e

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

func TestMCP_CoreSnapshotNetworkStorageDevtoolsPDF(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-core", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/dialogs"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#btn-alert"}, nil)

	// 1) Accessibility snapshot returns ref IDs.
	var snap struct {
		Refs     int    `json:"refs"`
		Snapshot string `json:"snapshot"`
	}
	mustCallToolJSON(t, ctx, c, "page_snapshot", map[string]any{"tab_id": tab.ID}, &snap)
	if snap.Refs == 0 || !strings.Contains(snap.Snapshot, "Alert") {
		t.Fatalf("unexpected page_snapshot: refs=%d snapshot=%q", snap.Refs, snap.Snapshot)
	}

	// 2) find_in_page + pdf_export.
	var findOut struct {
		Count int `json:"count"`
	}
	mustCallToolJSON(t, ctx, c, "find_in_page", map[string]any{"tab_id": tab.ID, "query": "Download"}, &findOut)
	if findOut.Count == 0 {
		t.Fatal("expected find_in_page to find 'Download'")
	}

	var pdfOut struct {
		FilePath string `json:"file_path"`
		Bytes    int    `json:"bytes"`
	}
	mustCallToolJSON(t, ctx, c, "pdf_export", map[string]any{"tab_id": tab.ID}, &pdfOut)
	defer func() { _ = os.Remove(pdfOut.FilePath) }()
	pdfBytes, err := os.ReadFile(pdfOut.FilePath)
	if err != nil || !strings.HasPrefix(string(pdfBytes), "%PDF-") {
		t.Fatalf("invalid exported PDF at %q (err=%v)", pdfOut.FilePath, err)
	}

	// 3) Network + console + trace + isolated-world check.
	mustCallToolJSON(t, ctx, c, "network_requests", map[string]any{"tab_id": tab.ID}, nil)
	mustCallToolJSON(t, ctx, c, "console_messages", map[string]any{"tab_id": tab.ID}, nil)
	mustCallToolJSON(t, ctx, c, "performance_trace_start", nil, nil)
	mustCallToolJSON(t, ctx, c, "reload", map[string]any{"tab_id": tab.ID}, nil)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#btn-alert"}, nil)
	var traceOut struct {
		Events int `json:"events"`
	}
	mustCallToolJSON(t, ctx, c, "performance_trace_stop", nil, &traceOut)
	if traceOut.Events == 0 {
		t.Fatal("expected tracing events > 0")
	}

	var netOut struct {
		Requests []struct {
			URL string `json:"url"`
		} `json:"requests"`
	}
	mustCallToolJSON(t, ctx, c, "network_requests", map[string]any{"tab_id": tab.ID}, &netOut)
	if len(netOut.Requests) == 0 {
		t.Fatal("expected captured network requests after reload")
	}

	// 4) Read-only DOM XML virtual file (dom_mirror + argentum://tabs/<id>/dom.xml + d* ref click + cleanup).
	var mirrorOut struct {
		Path     string `json:"path"`
		URI      string `json:"uri"`
		Refs     int    `json:"refs"`
		ReadOnly bool   `json:"readonly"`
	}
	mustCallToolJSON(t, ctx, c, "dom_mirror", map[string]any{"tab_id": tab.ID, "live": true}, &mirrorOut)
	if !mirrorOut.ReadOnly || mirrorOut.Refs == 0 {
		t.Fatalf("unexpected dom_mirror result: %+v", mirrorOut)
	}
	wantPrefix := filepath.Join(inst.UserDataDir, "mcp-dom")
	if !strings.HasPrefix(mirrorOut.Path, wantPrefix) {
		t.Fatalf("mirror path %q not under %q", mirrorOut.Path, wantPrefix)
	}
	st, err := os.Stat(mirrorOut.Path)
	if err != nil {
		t.Fatalf("Stat(%s): %v", mirrorOut.Path, err)
	}
	if st.Mode().Perm()&0o222 != 0 {
		t.Fatalf("expected read-only permissions on %s, got %o", mirrorOut.Path, st.Mode().Perm())
	}

	xmlBytes, err := os.ReadFile(mirrorOut.Path)
	if err != nil {
		t.Fatalf("ReadFile(%s): %v", mirrorOut.Path, err)
	}
	dec := xml.NewDecoder(bytes.NewReader(xmlBytes))
	for {
		_, derr := dec.Token()
		if derr == io.EOF {
			break
		}
		if derr != nil {
			t.Fatalf("DOM mirror is not valid XML 1.0: %v", derr)
		}
	}
	xmlText := string(xmlBytes)
	if strings.Contains(xmlText, "<script") || strings.Contains(xmlText, "<style") {
		t.Fatalf("expected <script> and <style> to be pruned from DOM mirror")
	}
	re := regexp.MustCompile(`<button[^>]*data-ag-ref="(d[0-9]+)"[^>]*id="btn-download"`)
	m := re.FindStringSubmatch(xmlText)
	if len(m) < 2 {
		reAlt := regexp.MustCompile(`<button[^>]*id="btn-download"[^>]*data-ag-ref="(d[0-9]+)"`)
		m = reAlt.FindStringSubmatch(xmlText)
	}
	if len(m) < 2 {
		t.Fatalf("could not find #btn-download with data-ag-ref in XML mirror")
	}
	btnRef := m[1]
	mustCallToolJSON(t, ctx, c, "element_box", map[string]any{"tab_id": tab.ID, "ref": btnRef}, nil)

	resContents, err := c.ReadResource(ctx, mirrorOut.URI)
	if err != nil || len(resContents) == 0 || !strings.Contains(resContents[0].Text, btnRef) {
		t.Fatalf("ReadResource(%s) failed or missing %s: %v", mirrorOut.URI, btnRef, err)
	}

	// Verify live mode updates the mirror on DOM mutation.
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{
		"tab_id":     tab.ID,
		"expression": `(() => { const d = document.createElement('div'); d.id = 'live-mirror-marker'; d.textContent = 'LIVE_SYNC_OK'; document.body.appendChild(d); return true; })()`,
	}, nil)
	deadline := time.Now().Add(4 * time.Second)
	liveUpdated := false
	for time.Now().Before(deadline) {
		if b, rerr := os.ReadFile(mirrorOut.Path); rerr == nil && strings.Contains(string(b), "LIVE_SYNC_OK") {
			liveUpdated = true
			break
		}
		time.Sleep(60 * time.Millisecond)
	}
	if !liveUpdated {
		t.Fatalf("expected live dom_mirror to reflect DOM mutation within 4s")
	}

	// Explicit clear removes the file; re-sync + client Close() also cleans up.
	mustCallToolJSON(t, ctx, c, "dom_mirror", map[string]any{"tab_id": tab.ID, "action": "clear"}, nil)
	if _, err := os.Stat(mirrorOut.Path); !os.IsNotExist(err) {
		t.Fatalf("expected mirror file removed on explicit clear, stat err=%v", err)
	}
	mustCallToolJSON(t, ctx, c, "dom_mirror", map[string]any{"tab_id": tab.ID}, nil)
	if _, err := os.Stat(mirrorOut.Path); err != nil {
		t.Fatalf("expected mirror file recreated: %v", err)
	}
	_ = c.Close()
	if _, err := os.Stat(mirrorOut.Path); !os.IsNotExist(err) {
		t.Fatalf("expected mirror file removed on client disconnect, stat err=%v", err)
	}
}
