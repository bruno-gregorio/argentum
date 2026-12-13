package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
)

func TestMCP_ScreenshotsFormatsAndOnDemandVideoStream(t *testing.T) {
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

	c := newInitializedMCPClient(t, ctx, inst, "agent-vid", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/media"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#anim"}, nil)

	// 1) Verify 0 active capturers while idle.
	var status struct {
		VideoCapturers int `json:"video_capturers"`
		AudioCapturers int `json:"audio_capturers"`
	}
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 0 || status.AudioCapturers != 0 {
		t.Fatalf("expected 0 capturers when idle, got %+v", status)
	}

	// 2) Screenshots in webp, png, and jpeg.
	var webpLen, pngLen int
	for _, fm := range []struct {
		fmt   string
		magic []byte
	}{
		{"webp", []byte("RIFF")},
		{"png", []byte("\x89PNG")},
		{"jpeg", []byte("\xff\xd8\xff")},
	} {
		res, err := c.CallTool(ctx, "screenshot", map[string]any{
			"tab_id":    tab.ID,
			"format":    fm.fmt,
			"max_width": 640,
		})
		if err != nil {
			t.Fatalf("screenshot(%s): %v", fm.fmt, err)
		}
		if len(res.Content) < 2 || res.Content[1].Type != "image" {
			t.Fatalf("expected image content block for %s", fm.fmt)
		}
		raw, err := base64.StdEncoding.DecodeString(res.Content[1].Data)
		if err != nil || !bytes.HasPrefix(raw, fm.magic) {
			t.Fatalf("invalid %s magic header (err=%v len=%d)", fm.fmt, err, len(raw))
		}
		if fm.fmt == "webp" {
			webpLen = len(raw)
		}
		if fm.fmt == "png" {
			pngLen = len(raw)
		}
	}
	if webpLen >= pngLen {
		t.Fatalf("expected webp (%d bytes) to be smaller than png (%d bytes)", webpLen, pngLen)
	}

	// 3) Video burst captures moving canvas frames.
	burstRes, err := c.CallTool(ctx, "stream_video_burst", map[string]any{
		"tab_id":      tab.ID,
		"count":       3,
		"interval_ms": 120,
		"format":      "webp",
	})
	if err != nil {
		t.Fatalf("stream_video_burst: %v", err)
	}
	if len(burstRes.Content) != 4 {
		t.Fatalf("expected 1 meta + 3 image blocks, got %d", len(burstRes.Content))
	}
	if burstRes.Content[1].Data == burstRes.Content[3].Data {
		t.Fatal("expected distinct frames across animated burst")
	}

	// 4) On-demand MJPEG stream on :port with dynamic configure and clean stop.
	var vs struct {
		StreamID string `json:"stream_id"`
		MJPEGURL string `json:"mjpeg_url"`
	}
	mustCallToolJSON(t, ctx, c, "stream_video_start", map[string]any{
		"tab_id":     tab.ID,
		"codec":      "mjpeg",
		"resolution": "480p",
		"fps":        15,
	}, &vs)
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 1 {
		t.Fatalf("expected 1 active video capturer, got %d", status.VideoCapturers)
	}

	streamCtx, streamCancel := context.WithTimeout(ctx, 5*time.Second)
	defer streamCancel()
	req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, vs.MJPEGURL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET MJPEG stream: %v", err)
	}
	buf := make([]byte, 4096)
	n, _ := io.ReadAtLeast(resp.Body, buf, 64)
	_ = resp.Body.Close()
	if !strings.Contains(resp.Header.Get("Content-Type"), "multipart/x-mixed-replace") || !bytes.Contains(buf[:n], []byte("Content-Type: image/jpeg")) {
		t.Fatalf("unexpected MJPEG response ct=%q head=%q", resp.Header.Get("Content-Type"), string(buf[:n]))
	}

	// Verify mid-stream configure and viewport invariance.
	mustCallToolJSON(t, ctx, c, "stream_video_configure", map[string]any{
		"stream_id":  vs.StreamID,
		"resolution": "720p",
	}, nil)
	mustCallToolJSON(t, ctx, c, "stream_video_stop", map[string]any{"stream_id": vs.StreamID}, nil)
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 0 {
		t.Fatalf("expected 0 video capturers after stop, got %d", status.VideoCapturers)
	}
}

func TestMCP_NativeWebMVP9AndAV1VideoStream(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()

	inst := launchArgentumWithMCP(t, mcpLaunchConfig{
		MCPPort:    0,
		Caps:       "all",
		WaitForMCP: true,
		Headless:   true,
	})
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	defer cancel()

	c := newInitializedMCPClient(t, ctx, inst, "agent-webm", "task-1")
	var ctrlStatus struct {
		ControlBridgeAvailable bool `json:"control_bridge_available"`
	}
	mustCallToolJSON(t, ctx, c, "argentum_stealth_status", nil, &ctrlStatus)
	if !ctrlStatus.ControlBridgeAvailable {
		t.Fatal("expected ControlBridge C++ backend to be connected")
	}

	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/media"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#anim"}, nil)

	for _, tc := range []struct {
		codec    string
		codecTag []byte
		resize   bool
	}{
		{codec: "vp9", codecTag: []byte("V_VP9"), resize: true},
		{codec: "av1", codecTag: []byte("V_AV1"), resize: false},
	} {
		var vs struct {
			StreamID string `json:"stream_id"`
			WebMURL  string `json:"webm_url"`
		}
		mustCallToolJSON(t, ctx, c, "stream_video_start", map[string]any{
			"tab_id":     tab.ID,
			"codec":      tc.codec,
			"resolution": "480p",
			"fps":        15,
		}, &vs)

		streamCtx, streamCancel := context.WithTimeout(ctx, 8*time.Second)
		req, _ := http.NewRequestWithContext(streamCtx, http.MethodGet, vs.WebMURL, nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			streamCancel()
			t.Fatalf("GET WebM(%s): %v", tc.codec, err)
		}
		buf := make([]byte, 8192)
		n, _ := io.ReadAtLeast(resp.Body, buf, 64)
		_ = resp.Body.Close()
		streamCancel()

		ebml := []byte{0x1A, 0x45, 0xDF, 0xA3}
		if !bytes.Contains(buf[:n], ebml) {
			t.Fatalf("expected EBML header in WebM %s stream (status=%d ct=%q read %d bytes hex=%x str=%q)", tc.codec, resp.StatusCode, resp.Header.Get("Content-Type"), n, buf[:n], string(buf[:n]))
		}
		if !bytes.Contains(buf[:n], tc.codecTag) {
			t.Fatalf("expected %s codec ID in WebM stream (read %d bytes)", string(tc.codecTag), n)
		}

		if tc.resize {
			var cfgRes struct {
				StreamResolution struct {
					Width  int `json:"width"`
					Height int `json:"height"`
				} `json:"stream_resolution"`
			}
			mustCallToolJSON(t, ctx, c, "stream_video_configure", map[string]any{
				"stream_id":  vs.StreamID,
				"resolution": "720p",
			}, &cfgRes)
			if cfgRes.StreamResolution.Width != 1280 || cfgRes.StreamResolution.Height != 720 {
				t.Fatalf("expected 1280x720 after resize, got %+v", cfgRes.StreamResolution)
			}
		}

		mustCallToolJSON(t, ctx, c, "stream_video_stop", map[string]any{"stream_id": vs.StreamID}, nil)
	}

	var status struct {
		VideoCapturers int `json:"video_capturers"`
		AudioCapturers int `json:"audio_capturers"`
	}
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 0 || status.AudioCapturers != 0 {
		t.Fatalf("expected 0 active capturers after stop, got %+v", status)
	}
}

func TestMCP_ScreenshotResizePresets(t *testing.T) {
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

	c := newInitializedMCPClient(t, ctx, inst, "agent-shot-res", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/media"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#anim"}, nil)
	mustCallToolJSON(t, ctx, c, "viewport_resize", map[string]any{"tab_id": tab.ID, "width": 1280, "height": 720}, nil)
	// Let viewport_resize's rAF-queued DOM resize event flush before attaching our guard listener.
	time.Sleep(150 * time.Millisecond)
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{
		"tab_id":     tab.ID,
		"expression": `(() => { window.__resizeEvents = 0; window.addEventListener('resize', () => { window.__resizeEvents++; }); return window.__resizeEvents; })()`,
	}, nil)

	for _, tc := range []struct {
		format string
		preset string
		maxW   int
		maxH   int
	}{
		{"webp", "480p", 854, 480},
		{"png", "360p", 640, 360},
		{"jpeg", "480p", 854, 480},
	} {
		var meta struct {
			Viewport struct {
				Width  int `json:"width"`
				Height int `json:"height"`
			} `json:"viewport"`
			OutputResolution struct {
				Width  int `json:"width"`
				Height int `json:"height"`
			} `json:"output_resolution"`
			ScaleX float64 `json:"scale_x"`
			ScaleY float64 `json:"scale_y"`
		}
		mustCallToolJSON(t, ctx, c, "screenshot", map[string]any{
			"tab_id":     tab.ID,
			"format":     tc.format,
			"resolution": tc.preset,
		}, &meta)
		if meta.Viewport.Width != 1280 || meta.Viewport.Height != 720 {
			t.Fatalf("screenshot(%s, %s) expected unchanged viewport 1280x720, got %+v", tc.format, tc.preset, meta.Viewport)
		}
		if meta.OutputResolution.Width <= 0 || meta.OutputResolution.Width > tc.maxW || meta.OutputResolution.Height > tc.maxH {
			t.Fatalf("screenshot(%s, %s) out of bounds: %+v", tc.format, tc.preset, meta)
		}
		if meta.ScaleX <= 0 || meta.ScaleX >= 1.0 || meta.ScaleY <= 0 || meta.ScaleY >= 1.0 {
			t.Fatalf("screenshot(%s, %s) expected scale < 1.0, got sx=%v sy=%v", tc.format, tc.preset, meta.ScaleX, meta.ScaleY)
		}
	}

	var resizeCount struct {
		Value int `json:"value"`
	}
	mustCallToolJSON(t, ctx, c, "eval_js", map[string]any{
		"tab_id":     tab.ID,
		"expression": `window.__resizeEvents`,
	}, &resizeCount)
	if resizeCount.Value != 0 {
		t.Fatalf("expected zero DOM resize events during post-capture screenshot scaling, got %d", resizeCount.Value)
	}
}
