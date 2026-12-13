package e2e

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/media"
)

func TestMCP_AudioStreamStrictlyOnDemand(t *testing.T) {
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

	c := newInitializedMCPClient(t, ctx, inst, "agent-aud-ondemand", "task-1")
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
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#tone-440"}, nil)

	// Strictly 0 active capturers before starting audio.
	var status struct {
		VideoCapturers int `json:"video_capturers"`
		AudioCapturers int `json:"audio_capturers"`
	}
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 0 || status.AudioCapturers != 0 {
		t.Fatalf("expected 0 active capturers when idle, got %+v", status)
	}

	var as struct {
		StreamID string `json:"stream_id"`
		Format   string `json:"format"`
		HTTPURL  string `json:"http_url"`
	}
	mustCallToolJSON(t, ctx, c, "stream_audio_start", map[string]any{
		"tab_id": tab.ID,
		"format": "ogg",
	}, &as)
	if as.StreamID == "" || as.Format != "ogg" {
		t.Fatalf("unexpected stream_audio_start result: %+v", as)
	}

	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.AudioCapturers != 1 {
		t.Fatalf("expected 1 active audio capturer while streaming, got %+v", status)
	}

	mustCallToolJSON(t, ctx, c, "stream_audio_stop", map[string]any{"stream_id": as.StreamID}, nil)
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 0 || status.AudioCapturers != 0 {
		t.Fatalf("expected 0 active capturers after stop, got %+v", status)
	}
}

func TestMCP_TabAudioLoopbackWhileMuted(t *testing.T) {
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

	c := newInitializedMCPClient(t, ctx, inst, "agent-audio", "task-1")
	var tab struct {
		ID string `json:"tab_id"`
	}
	mustCallToolJSON(t, ctx, c, "tab_create", map[string]any{"url": srv.URL + "/sites/mcp/media"}, &tab)
	mustCallToolJSON(t, ctx, c, "wait_for", map[string]any{"tab_id": tab.ID, "selector": "#tone-440"}, nil)

	// Start 440Hz sine oscillator with a real user click to unlock WebAudio.
	mustCallToolJSON(t, ctx, c, "mouse_click", map[string]any{"tab_id": tab.ID, "selector": "#tone-440"}, nil)

	// Mute tab output for local PC speakers via ControlBridge, verify tab_audio_state.
	mustCallToolJSON(t, ctx, c, "tab_set_muted", map[string]any{"tab_id": tab.ID, "muted": true}, nil)
	var audioSt struct {
		Muted bool `json:"muted"`
	}
	mustCallToolJSON(t, ctx, c, "tab_audio_state", map[string]any{"tab_id": tab.ID}, &audioSt)
	if !audioSt.Muted {
		t.Fatal("expected tab_audio_state muted=true")
	}

	// Capture an inline WAV clip while tab is muted; Goertzel 440Hz peak must stand out clearly over 880Hz.
	clipRes, err := c.CallTool(ctx, "audio_capture_clip", map[string]any{
		"tab_id":      tab.ID,
		"duration_ms": 600,
		"format":      "wav",
	})
	if err != nil {
		t.Fatalf("audio_capture_clip: %v", err)
	}
	if len(clipRes.Content) < 2 || clipRes.Content[1].Type != "audio" || clipRes.Content[1].MimeType != "audio/wav" {
		t.Fatalf("expected audio/wav block, got %+v", clipRes.Content)
	}
	wavBytes, err := base64.StdEncoding.DecodeString(clipRes.Content[1].Data)
	if err != nil || !bytes.HasPrefix(wavBytes, []byte("RIFF")) || len(wavBytes) <= 44 {
		t.Fatalf("invalid captured WAV payload: err=%v len=%d", err, len(wavBytes))
	}
	samples, sr := media.PCM16MonoFromWAV(wavBytes)
	if sr <= 0 || len(samples) < sr/10 {
		t.Fatalf("unexpected decoded PCM samples: sr=%d len=%d", sr, len(samples))
	}
	mag440 := media.GoertzelMagnitude(samples, float64(sr), 440)
	mag880 := media.GoertzelMagnitude(samples, float64(sr), 880)
	if mag440 < 0.05 || mag440 < 3.0*mag880 {
		t.Fatalf("expected strong 440Hz tone in muted tab loopback (mag440=%.4f, mag880=%.4f)", mag440, mag880)
	}

	// Also verify live Ogg/Opus HTTP stream with mute_local_output=true.
	var as struct {
		StreamID string `json:"stream_id"`
		HTTPURL  string `json:"http_url"`
	}
	mustCallToolJSON(t, ctx, c, "stream_audio_start", map[string]any{
		"tab_id":            tab.ID,
		"format":            "ogg",
		"mute_local_output": true,
	}, &as)

	reqCtx, reqCancel := context.WithTimeout(ctx, 5*time.Second)
	defer reqCancel()
	req, _ := http.NewRequestWithContext(reqCtx, http.MethodGet, as.HTTPURL, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET Ogg stream: %v", err)
	}
	buf := make([]byte, 4096)
	n, _ := io.ReadAtLeast(resp.Body, buf, 128)
	_ = resp.Body.Close()
	ogg := buf[:n]
	if !bytes.HasPrefix(ogg, []byte("OggS")) || !bytes.Contains(ogg, []byte("OpusHead")) || !bytes.Contains(ogg, []byte("OpusTags")) {
		t.Fatalf("expected valid Ogg/Opus headers in stream (len=%d)", n)
	}

	mustCallToolJSON(t, ctx, c, "stream_audio_stop", map[string]any{"stream_id": as.StreamID}, nil)
	var status struct {
		VideoCapturers int `json:"video_capturers"`
		AudioCapturers int `json:"audio_capturers"`
	}
	mustCallToolJSON(t, ctx, c, "media_status", nil, &status)
	if status.VideoCapturers != 0 || status.AudioCapturers != 0 {
		t.Fatalf("expected 0 active capturers after stop, got %+v", status)
	}
}

