package e2e

import (
	"context"
	"net/http/httptest"
	"os"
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
		Caps:       "all",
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
}
