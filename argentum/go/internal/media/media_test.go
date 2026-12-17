package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

type mockMediaBackend struct {
	hasCB         bool
	mgr           *Manager
	audioStopped  chan string
}

func (m *mockMediaBackend) SendCDP(context.Context, string, string, any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (m *mockMediaBackend) SubscribeCDPEvents(func(string, string, json.RawMessage)) func() {
	return func() {}
}
func (m *mockMediaBackend) HasControlBridge() bool { return m.hasCB }
func (m *mockMediaBackend) StartNativeVideo(context.Context, map[string]any) (json.RawMessage, error) {
	return json.RawMessage(`{}`), nil
}
func (m *mockMediaBackend) ConfigureNativeVideo(context.Context, map[string]any) error { return nil }
func (m *mockMediaBackend) StopNativeVideo(context.Context, string) error              { return nil }
func (m *mockMediaBackend) StartNativeAudio(_ context.Context, params map[string]any) (json.RawMessage, error) {
	if m.mgr != nil {
		sid, _ := params["streamId"].(string)
		fmtName, _ := params["format"].(string)
		go func() {
			time.Sleep(10 * time.Millisecond)
			if fmtName == "wav" {
				pcm := make([]byte, 480*2*2) // 10ms stereo PCM16
				pcm[0], pcm[1] = 0x10, 0x20
				m.mgr.PublishNativeAudioChunk(sid, pcm, 48000, 2, 0.25)
			} else {
				m.mgr.PublishNativeAudioChunk(sid, []byte{0xf8, 0xff, 0xfe}, 48000, 2, 0.2)
			}
		}()
	}
	return json.RawMessage(`{}`), nil
}
func (m *mockMediaBackend) StopNativeAudio(_ context.Context, id string) error {
	if m.audioStopped != nil {
		select {
		case m.audioStopped <- id:
		default:
		}
	}
	return nil
}
func (m *mockMediaBackend) NativeCapturerCounts(context.Context) (int, int, error) {
	return 0, 0, nil
}

func TestOggOpusFramingAndGoertzel440Hz(t *testing.T) {
	var buf bytes.Buffer
	ow := NewOggOpusWriter(&buf, 1234)
	if err := ow.WriteHeaders(48000, 2); err != nil {
		t.Fatalf("WriteHeaders: %v", err)
	}
	if err := ow.WritePacket([]byte{0xf8, 0xff, 0xfe}, 960, true); err != nil {
		t.Fatalf("WritePacket: %v", err)
	}
	out := buf.Bytes()
	if !bytes.HasPrefix(out, []byte("OggS")) || !bytes.Contains(out, []byte("OpusHead")) || !bytes.Contains(out, []byte("OpusTags")) {
		t.Fatalf("invalid Ogg/Opus framing")
	}

	// Synthesize 440 Hz PCM16 WAV and verify Goertzel peak beats off-frequency 880 Hz.
	const sr = 48000
	const n = 4800 // 100ms
	pcm := make([]byte, n*2)
	for i := 0; i < n; i++ {
		v := math.Sin(2.0 * math.Pi * 440.0 * float64(i) / float64(sr))
		s := int16(v * 20000)
		binary.LittleEndian.PutUint16(pcm[i*2:i*2+2], uint16(s))
	}
	wav := EncodeWAV16(pcm, sr, 1)
	samples, gotSR := PCM16MonoFromWAV(wav)
	if gotSR != sr || len(samples) != n {
		t.Fatalf("unexpected WAV decode sr=%d len=%d", gotSR, len(samples))
	}
	mag440 := GoertzelMagnitude(samples, float64(gotSR), 440)
	mag880 := GoertzelMagnitude(samples, float64(gotSR), 880)
	if mag440 < 0.5 || mag880 > 0.05 {
		t.Fatalf("expected strong 440Hz peak (got 440=%.3f, 880=%.3f)", mag440, mag880)
	}
}

func TestMediaManagerStrictlyOnDemandAndRoutes(t *testing.T) {
	mgr := NewManager(&mockMediaBackend{hasCB: false})
	v, a := mgr.Counts(context.Background())
	if v != 0 || a != 0 {
		t.Fatalf("expected 0 active capturers when idle, got v=%d a=%d", v, a)
	}

	mux := http.NewServeMux()
	mgr.RegisterRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	// Route must return 404 when no stream is started (zero always-on capture).
	resp, err := http.Get(srv.URL + "/streams/video/tab-1/mjpeg")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("expected 404 when stream idle, got %d", resp.StatusCode)
	}

	st, err := mgr.StartVideo(context.Background(), StartVideoOptions{
		TabID:      "tab-1",
		Codec:      "mjpeg",
		Resolution: "480p",
		ViewportW:  1280,
		ViewportH:  720,
	})
	if err != nil {
		t.Fatalf("StartVideo: %v", err)
	}
	v, _ = mgr.Counts(context.Background())
	if v != 1 {
		t.Fatalf("expected 1 active video capturer, got %d", v)
	}
	if _, err := mgr.ConfigureVideo(context.Background(), st.ID, "720p", 0, 0, 20, 0); err != nil {
		t.Fatalf("ConfigureVideo: %v", err)
	}
	if st.MaxWidth != 1280 || st.MaxHeight != 720 {
		t.Fatalf("expected 1280x720 after configure, got %dx%d", st.MaxWidth, st.MaxHeight)
	}

	mgr.StopVideo(st.ID)
	v, a = mgr.Counts(context.Background())
	if v != 0 || a != 0 {
		t.Fatalf("expected 0 active capturers after stop, got v=%d a=%d", v, a)
	}
}

func TestCaptureAudioClipAndTeardown(t *testing.T) {
	be := &mockMediaBackend{hasCB: true, audioStopped: make(chan string, 4)}
	mgr := NewManager(be)
	be.mgr = mgr

	wavBytes, mimeType, rms, err := mgr.CaptureAudioClip(context.Background(), StartAudioOptions{
		TabID:           "tab-aud",
		TargetID:        "tgt-aud",
		AgentID:         "agent-1",
		Format:          "wav",
		MuteLocalOutput: true,
	}, 60*time.Millisecond)
	if err != nil {
		t.Fatalf("CaptureAudioClip wav: %v", err)
	}
	if mimeType != "audio/wav" || !bytes.HasPrefix(wavBytes, []byte("RIFF")) || len(wavBytes) <= 44 || rms <= 0 {
		t.Fatalf("unexpected wav clip: mime=%s len=%d rms=%v", mimeType, len(wavBytes), rms)
	}

	oggBytes, oggMime, _, err := mgr.CaptureAudioClip(context.Background(), StartAudioOptions{
		TabID:    "tab-aud",
		TargetID: "tgt-aud",
		AgentID:  "agent-1",
		Format:   "ogg",
	}, 60*time.Millisecond)
	if err != nil {
		t.Fatalf("CaptureAudioClip ogg: %v", err)
	}
	if oggMime != "audio/ogg" || !bytes.HasPrefix(oggBytes, []byte("OggS")) || !bytes.Contains(oggBytes, []byte("OpusHead")) {
		t.Fatalf("unexpected ogg clip: mime=%s len=%d", oggMime, len(oggBytes))
	}

	if v, a := mgr.Counts(context.Background()); v != 0 || a != 0 {
		t.Fatalf("expected 0 active capturers after CaptureAudioClip, got v=%d a=%d", v, a)
	}
	if len(be.audioStopped) < 2 {
		t.Fatalf("expected StopNativeAudio called twice, got %d", len(be.audioStopped))
	}
}

func TestDownscaleImageIfNeededBilinear(t *testing.T) {
	// 100x50 image: top half black, bottom half white to verify smooth bilinear scaling.
	src := image.NewRGBA(image.Rect(0, 0, 100, 50))
	for y := 0; y < 50; y++ {
		v := uint8(0)
		if y >= 25 {
			v = 255
		}
		for x := 0; x < 100; x++ {
			src.SetRGBA(x, y, color.RGBA{R: v, G: v, B: v, A: 255})
		}
	}
	var rawPNG bytes.Buffer
	if err := png.Encode(&rawPNG, src); err != nil {
		t.Fatal(err)
	}

	outPNG, ow, oh, err := DownscaleImageIfNeeded(rawPNG.Bytes(), "png", 50, 25, 80)
	if err != nil {
		t.Fatalf("DownscaleImageIfNeeded png: %v", err)
	}
	if ow != 50 || oh != 25 || len(outPNG) == 0 {
		t.Fatalf("unexpected PNG dims %dx%d len=%d", ow, oh, len(outPNG))
	}
	decoded, err := png.Decode(bytes.NewReader(outPNG))
	if err != nil {
		t.Fatalf("decode scaled png: %v", err)
	}
	// Seam row should show interpolated gray (neither pure 0 nor 255).
	rMid, _, _, _ := decoded.At(25, 12).RGBA()
	mid8 := rMid >> 8
	if mid8 == 0 || mid8 == 255 {
		t.Fatalf("expected bilinear seam interpolation (0 < gray < 255), got %d", mid8)
	}

	outJPG, jw, jh, err := DownscaleImageIfNeeded(rawPNG.Bytes(), "jpeg", 40, 40, 85)
	if err != nil {
		t.Fatalf("DownscaleImageIfNeeded jpeg: %v", err)
	}
	if jw != 40 || jh != 20 || !bytes.HasPrefix(outJPG, []byte{0xff, 0xd8}) {
		t.Fatalf("unexpected JPEG output dims=%dx%d len=%d", jw, jh, len(outJPG))
	}
}

func TestAudioStreamServedAtItsURL(t *testing.T) {
	backend := &mockMediaBackend{hasCB: true}
	mgr := NewManager(backend)
	mux := http.NewServeMux()
	mgr.RegisterRoutes(mux)
	srv := httptest.NewServer(mux)
	defer srv.Close()

	for _, format := range []string{"wav", "pcm16"} {
		t.Run(format, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			st, err := mgr.StartAudio(ctx, StartAudioOptions{TabID: "tab-1", AgentID: "a", Format: format})
			if err != nil {
				t.Fatal(err)
			}
			req, _ := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/streams/audio/tab-1."+format, nil)
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = resp.Body.Close() }()
			if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Type") != "audio/wav" {
				t.Fatalf("status %d, type %q", resp.StatusCode, resp.Header.Get("Content-Type"))
			}
			head := make([]byte, 44)
			if _, err := io.ReadFull(resp.Body, head); err != nil {
				t.Fatal(err)
			}
			if string(head[0:4]) != "RIFF" || string(head[8:12]) != "WAVE" || binary.LittleEndian.Uint32(head[40:44]) != 0xFFFFFFFF {
				t.Fatalf("not a streaming WAV header: % x", head)
			}
			mgr.PublishNativeAudioChunk(st.ID, []byte{1, 2, 3, 4}, 48000, 2, 0)
			pcm := make([]byte, 4)
			if _, err := io.ReadFull(resp.Body, pcm); err != nil || !bytes.Equal(pcm, []byte{1, 2, 3, 4}) {
				t.Fatalf("pcm = %v, %v", pcm, err)
			}
			mgr.StopAudio(st.ID)
		})
	}
}

// TestConfigureVideoKeepsUnsetFields checks that configuring one setting leaves the others as they are.
func TestConfigureVideoKeepsUnsetFields(t *testing.T) {
	mgr := NewManager(&mockMediaBackend{hasCB: false})
	st, err := mgr.StartVideo(context.Background(), StartVideoOptions{
		TabID: "tab-1", Codec: "mjpeg", Resolution: "360p", ViewportW: 1440, ViewportH: 788,
	})
	if err != nil {
		t.Fatalf("StartVideo: %v", err)
	}
	defer mgr.StopVideo(st.ID)
	if _, err := mgr.ConfigureVideo(context.Background(), st.ID, "", 0, 0, 2, 0); err != nil {
		t.Fatalf("ConfigureVideo: %v", err)
	}
	if st.MaxWidth != 640 || st.MaxHeight != 360 || st.FPS != 2 {
		t.Fatalf("after setting only fps: %dx%d at %d fps, want 640x360 at 2 fps", st.MaxWidth, st.MaxHeight, st.FPS)
	}
}
