package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Backend abstracts CDP + ControlBridge calls needed by the on-demand media manager.
type Backend interface {
	SendCDP(ctx context.Context, cdpSessionID, method string, params any) (json.RawMessage, error)
	SubscribeCDPEvents(fn func(method, sessionID string, params json.RawMessage)) (unsubscribe func())
	HasControlBridge() bool
	StartNativeVideo(ctx context.Context, params map[string]any) (json.RawMessage, error)
	ConfigureNativeVideo(ctx context.Context, params map[string]any) error
	StopNativeVideo(ctx context.Context, streamID string) error
	StartNativeAudio(ctx context.Context, params map[string]any) (json.RawMessage, error)
	StopNativeAudio(ctx context.Context, streamID string) error
	NativeCapturerCounts(ctx context.Context) (video, audio int, err error)
}

// ResolutionDims resolves preset names ("360p", "480p", "720p", "1080p", "native") or explicit bounds.
func ResolutionDims(preset string, maxW, maxH, viewportW, viewportH int) (int, int, error) {
	switch strings.ToLower(strings.TrimSpace(preset)) {
	case "":
		if maxW <= 0 && maxH <= 0 {
			return viewportW, viewportH, nil
		}
		return maxW, maxH, nil
	case "360p":
		return 640, 360, nil
	case "480p":
		return 854, 480, nil
	case "720p":
		return 1280, 720, nil
	case "1080p":
		return 1920, 1080, nil
	case "native":
		return viewportW, viewportH, nil
	default:
		return 0, 0, fmt.Errorf("unsupported resolution preset %q", preset)
	}
}

// ImageDimensions extracts width and height from PNG, JPEG, or WebP bytes.
func ImageDimensions(data []byte) (int, int, error) {
	if len(data) >= 24 && string(data[0:4]) == "RIFF" && string(data[8:12]) == "WEBP" {
		return parseWebPDimensions(data)
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return 0, 0, err
	}
	return cfg.Width, cfg.Height, nil
}

func parseWebPDimensions(b []byte) (int, int, error) {
	if len(b) < 30 {
		return 0, 0, errors.New("truncated webp")
	}
	chunk := string(b[12:16])
	switch chunk {
	case "VP8X":
		w := 1 + int(b[24]) | int(b[25])<<8 | int(b[26])<<16
		h := 1 + int(b[27]) | int(b[28])<<8 | int(b[29])<<16
		return w, h, nil
	case "VP8 ":
		if len(b) < 30 || b[23] != 0x9d || b[24] != 0x01 || b[25] != 0x2a {
			return 0, 0, errors.New("invalid VP8 keyframe")
		}
		w := int(binary.LittleEndian.Uint16(b[26:28])) & 0x3fff
		h := int(binary.LittleEndian.Uint16(b[28:30])) & 0x3fff
		return w, h, nil
	case "VP8L":
		if len(b) < 25 || b[20] != 0x2f {
			return 0, 0, errors.New("invalid VP8L bitstream")
		}
		bits := binary.LittleEndian.Uint32(b[21:25])
		w := int(bits&0x3fff) + 1
		h := int((bits>>14)&0x3fff) + 1
		return w, h, nil
	default:
		return 0, 0, fmt.Errorf("unsupported webp chunk %q", chunk)
	}
}

// DownscaleImageIfNeeded downscales PNG/JPEG images to fit within maxW/maxH using bilinear sampling.
// WebP images exceeding maxW/maxH are only downscaled if decoded externally; when CDP maxWidth is unavailable,
// PNG/JPEG fallback handles exact resizing cleanly in pure Go.
func DownscaleImageIfNeeded(data []byte, format string, maxW, maxH, quality int) ([]byte, int, int, error) {
	w, h, err := ImageDimensions(data)
	if err != nil {
		return data, 0, 0, nil
	}
	if (maxW <= 0 || w <= maxW) && (maxH <= 0 || h <= maxH) {
		return data, w, h, nil
	}
	if strings.EqualFold(format, "webp") {
		return data, w, h, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return data, w, h, nil
	}

	scale := 1.0
	if maxW > 0 && w > maxW {
		if s := float64(maxW) / float64(w); s < scale {
			scale = s
		}
	}
	if maxH > 0 && h > maxH {
		if s := float64(maxH) / float64(h); s < scale {
			scale = s
		}
	}
	dstW := max(1, int(math.Round(float64(w)*scale)))
	dstH := max(1, int(math.Round(float64(h)*scale)))

	srcBounds := img.Bounds()
	srcRGBA, ok := img.(*image.RGBA)
	if !ok {
		converted := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.Draw(converted, converted.Bounds(), img, srcBounds.Min, draw.Src)
		srcRGBA = converted
		srcBounds = srcRGBA.Bounds()
	}

	dst := image.NewRGBA(image.Rect(0, 0, dstW, dstH))
	xRatio := float64(w) / float64(dstW)
	yRatio := float64(h) / float64(dstH)
	for y := 0; y < dstH; y++ {
		fy := (float64(y)+0.5)*yRatio - 0.5
		if fy < 0 {
			fy = 0
		}
		y0 := int(fy)
		y1 := min(y0+1, h-1)
		wy := fy - float64(y0)
		wy0 := 1.0 - wy
		row0 := srcRGBA.PixOffset(srcBounds.Min.X, srcBounds.Min.Y+y0)
		row1 := srcRGBA.PixOffset(srcBounds.Min.X, srcBounds.Min.Y+y1)
		dstRow := y * dst.Stride

		for x := 0; x < dstW; x++ {
			fx := (float64(x)+0.5)*xRatio - 0.5
			if fx < 0 {
				fx = 0
			}
			x0 := int(fx)
			x1 := min(x0+1, w-1)
			wx := fx - float64(x0)
			wx0 := 1.0 - wx

			p00 := row0 + x0*4
			p10 := row0 + x1*4
			p01 := row1 + x0*4
			p11 := row1 + x1*4

			w00 := wx0 * wy0
			w10 := wx * wy0
			w01 := wx0 * wy
			w11 := wx * wy

			di := dstRow + x*4
			dst.Pix[di+0] = uint8(float64(srcRGBA.Pix[p00+0])*w00 + float64(srcRGBA.Pix[p10+0])*w10 + float64(srcRGBA.Pix[p01+0])*w01 + float64(srcRGBA.Pix[p11+0])*w11 + 0.5)
			dst.Pix[di+1] = uint8(float64(srcRGBA.Pix[p00+1])*w00 + float64(srcRGBA.Pix[p10+1])*w10 + float64(srcRGBA.Pix[p01+1])*w01 + float64(srcRGBA.Pix[p11+1])*w11 + 0.5)
			dst.Pix[di+2] = uint8(float64(srcRGBA.Pix[p00+2])*w00 + float64(srcRGBA.Pix[p10+2])*w10 + float64(srcRGBA.Pix[p01+2])*w01 + float64(srcRGBA.Pix[p11+2])*w11 + 0.5)
			dst.Pix[di+3] = uint8(float64(srcRGBA.Pix[p00+3])*w00 + float64(srcRGBA.Pix[p10+3])*w10 + float64(srcRGBA.Pix[p01+3])*w01 + float64(srcRGBA.Pix[p11+3])*w11 + 0.5)
		}
	}

	var buf bytes.Buffer
	switch strings.ToLower(format) {
	case "jpeg", "jpg":
		if quality <= 0 || quality > 100 {
			quality = 80
		}
		if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: quality}); err != nil {
			return nil, 0, 0, err
		}
	default:
		if err := png.Encode(&buf, dst); err != nil {
			return nil, 0, 0, err
		}
	}
	return buf.Bytes(), dstW, dstH, nil
}

// VideoFrame carries one encoded frame or WebM chunk for live consumers.
type VideoFrame struct {
	Data      []byte
	Width     int
	Height    int
	Timestamp time.Time
}

// VideoStream represents an active, strictly on-demand tab video capture session.
type VideoStream struct {
	ID           string
	TabID        string
	CDPSessionID string
	TargetID     string
	AgentID      string
	Codec        string // vp9, av1, mjpeg, webp
	Native       bool
	Resolution   string
	MaxWidth     int
	MaxHeight    int
	FPS          int
	Quality      int
	BitrateKbps  int
	ViewportW    int
	ViewportH    int

	mu          sync.Mutex
	subscribers map[chan VideoFrame]struct{}
	lastFrame   *VideoFrame
	initHeader  []byte
	initDone    bool
	closed      bool
	unsubCDP    func()
	stopFn      func()
}

var (
	webmEBMLMagic    = []byte{0x1A, 0x45, 0xDF, 0xA3}
	webmClusterMagic = []byte{0x1F, 0x43, 0xB6, 0x75}
)

func (s *VideoStream) subscribe() (chan VideoFrame, func()) {
	ch := make(chan VideoFrame, 64)
	s.mu.Lock()
	if s.closed {
		close(ch)
		s.mu.Unlock()
		return ch, func() {}
	}
	if s.Native && len(s.initHeader) > 0 {
		hdr := make([]byte, len(s.initHeader))
		copy(hdr, s.initHeader)
		ch <- VideoFrame{Data: hdr, Width: s.MaxWidth, Height: s.MaxHeight, Timestamp: time.Now().UTC()}
	}
	if s.lastFrame != nil {
		if !s.Native {
			ch <- *s.lastFrame
		} else if cIdx := bytes.Index(s.lastFrame.Data, webmClusterMagic); bytes.HasPrefix(s.lastFrame.Data, webmEBMLMagic) && cIdx >= 0 {
			cp := *s.lastFrame
			cp.Data = append([]byte(nil), s.lastFrame.Data[cIdx:]...)
			ch <- cp
		} else if !bytes.HasPrefix(s.lastFrame.Data, webmEBMLMagic) && !bytes.Equal(s.lastFrame.Data, s.initHeader) {
			ch <- *s.lastFrame
		}
	}
	s.subscribers[ch] = struct{}{}
	s.mu.Unlock()
	return ch, func() {
		s.mu.Lock()
		if _, ok := s.subscribers[ch]; ok {
			delete(s.subscribers, ch)
			close(ch)
		}
		s.mu.Unlock()
	}
}

func (s *VideoStream) publish(frame VideoFrame) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return
	}
	if s.Native {
		if bytes.HasPrefix(frame.Data, webmEBMLMagic) {
			s.initHeader = nil
			s.initDone = false
		}
		if !s.initDone && len(s.initHeader) < 65536 {
			s.initHeader = append(s.initHeader, frame.Data...)
			if cIdx := bytes.Index(s.initHeader, webmClusterMagic); cIdx > 0 {
				s.initHeader = append([]byte(nil), s.initHeader[:cIdx]...)
				s.initDone = true
			}
		}
	}
	cp := frame
	s.lastFrame = &cp
	for ch := range s.subscribers {
		select {
		case ch <- frame:
		default:
			// Drop oldest frame to keep live preview low-latency.
			select {
			case <-ch:
			default:
			}
			select {
			case ch <- frame:
			default:
			}
		}
	}
}

func (s *VideoStream) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	unsub := s.unsubCDP
	stopFn := s.stopFn
	for ch := range s.subscribers {
		close(ch)
		delete(s.subscribers, ch)
	}
	s.mu.Unlock()

	if unsub != nil {
		unsub()
	}
	if stopFn != nil {
		stopFn()
	}
}

// AudioChunk carries encoded or PCM audio data for an active audio stream.
type AudioChunk struct {
	Data       []byte
	SampleRate int
	Channels   int
	RMS        float64
}

// AudioStream represents an active, strictly on-demand tab audio loopback capture session.
type AudioStream struct {
	ID              string
	TabID           string
	TargetID        string
	AgentID         string
	Format          string // ogg, webm, wav, pcm16
	BitrateKbps     int
	SampleRate      int
	Channels        int
	MuteLocalOutput bool

	mu          sync.Mutex
	subscribers map[chan AudioChunk]struct{}
	closed      bool
	stopFn      func()
}

func (a *AudioStream) subscribe() (chan AudioChunk, func()) {
	ch := make(chan AudioChunk, 32)
	a.mu.Lock()
	if a.closed {
		close(ch)
		a.mu.Unlock()
		return ch, func() {}
	}
	a.subscribers[ch] = struct{}{}
	a.mu.Unlock()
	return ch, func() {
		a.mu.Lock()
		if _, ok := a.subscribers[ch]; ok {
			delete(a.subscribers, ch)
			close(ch)
		}
		a.mu.Unlock()
	}
}

func (a *AudioStream) close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	stopFn := a.stopFn
	for ch := range a.subscribers {
		close(ch)
		delete(a.subscribers, ch)
	}
	a.mu.Unlock()
	if stopFn != nil {
		stopFn()
	}
}

// StartVideoOptions configures an on-demand video stream.
type StartVideoOptions struct {
	TabID        string
	TargetID     string
	CDPSessionID string
	AgentID      string
	Codec        string // vp9, av1, mjpeg, webp
	Resolution   string // 360p, 480p, 720p, 1080p, native
	MaxWidth     int
	MaxHeight    int
	FPS          int
	Quality      int
	BitrateKbps  int
	ViewportW    int
	ViewportH    int
}

// StartAudioOptions configures an on-demand audio loopback stream.
type StartAudioOptions struct {
	TabID           string
	TargetID        string
	AgentID         string
	Format          string // ogg, webm, wav, pcm16
	BitrateKbps     int
	SampleRate      int
	Channels        int
	MuteLocalOutput bool
}

// Manager manages strictly on-demand video & audio streams and mounts passive HTTP/WS handlers.
type Manager struct {
	backend Backend
	nextID  atomic.Int64

	mu           sync.RWMutex
	videoByID    map[string]*VideoStream
	videoByTab   map[string]*VideoStream
	audioByID    map[string]*AudioStream
	audioByTab   map[string]*AudioStream
	capturingCnt atomic.Int64
}

// NewManager creates an idle media Manager with zero active capturers.
func NewManager(backend Backend) *Manager {
	return &Manager{
		backend:    backend,
		videoByID:  make(map[string]*VideoStream),
		videoByTab: make(map[string]*VideoStream),
		audioByID:  make(map[string]*AudioStream),
		audioByTab: make(map[string]*AudioStream),
	}
}

// Counts returns active video and audio capturer counts (always 0 when idle).
func (m *Manager) Counts(ctx context.Context) (videoCount, audioCount int) {
	m.mu.RLock()
	videoCount = len(m.videoByID)
	audioCount = len(m.audioByID)
	m.mu.RUnlock()

	if m.backend != nil && m.backend.HasControlBridge() {
		if nv, na, err := m.backend.NativeCapturerCounts(ctx); err == nil {
			if nv > videoCount {
				videoCount = nv
			}
			if na > audioCount {
				audioCount = na
			}
		}
	}
	return videoCount, audioCount
}

// StartVideo attaches an on-demand video capturer (native Viz if ControlBridge is available for vp9/av1, or CDP Page.startScreencast).
func (m *Manager) StartVideo(ctx context.Context, opts StartVideoOptions) (*VideoStream, error) {
	codec := strings.ToLower(strings.TrimSpace(opts.Codec))
	if codec == "" {
		if m.backend != nil && m.backend.HasControlBridge() {
			codec = "vp9"
		} else {
			codec = "mjpeg"
		}
	}
	if opts.FPS <= 0 {
		opts.FPS = 15
	}
	if opts.Quality <= 0 || opts.Quality > 100 {
		opts.Quality = 75
	}
	maxW, maxH, err := ResolutionDims(opts.Resolution, opts.MaxWidth, opts.MaxHeight, opts.ViewportW, opts.ViewportH)
	if err != nil {
		return nil, err
	}

	// Replace any existing stream for the same tab cleanly.
	m.StopVideoForTab(opts.TabID)

	id := fmt.Sprintf("vs-%d", m.nextID.Add(1))
	st := &VideoStream{
		ID:           id,
		TabID:        opts.TabID,
		CDPSessionID: opts.CDPSessionID,
		TargetID:     opts.TargetID,
		AgentID:      opts.AgentID,
		Codec:        codec,
		Resolution:   opts.Resolution,
		MaxWidth:     maxW,
		MaxHeight:    maxH,
		FPS:          opts.FPS,
		Quality:      opts.Quality,
		BitrateKbps:  opts.BitrateKbps,
		ViewportW:    opts.ViewportW,
		ViewportH:    opts.ViewportH,
		subscribers:  make(map[chan VideoFrame]struct{}),
	}

	if (codec == "vp9" || codec == "av1") && m.backend != nil && m.backend.HasControlBridge() {
		st.Native = true
		if _, err := m.backend.StartNativeVideo(ctx, map[string]any{
			"streamId":    id,
			"targetId":    opts.TargetID,
			"codec":       codec,
			"maxWidth":    maxW,
			"maxHeight":   maxH,
			"fps":         opts.FPS,
			"bitrateKbps": opts.BitrateKbps,
		}); err != nil {
			return nil, fmt.Errorf("start native video capture: %w", err)
		}
		st.stopFn = func() {
			_ = m.backend.StopNativeVideo(context.Background(), id)
		}
	} else if m.backend != nil {
		cdpFormat := "jpeg"
		if codec == "webp" {
			cdpFormat = "webp"
		}
		st.unsubCDP = m.backend.SubscribeCDPEvents(func(method, sessionID string, params json.RawMessage) {
			if method != "Page.screencastFrame" || sessionID != opts.CDPSessionID {
				return
			}
			var ev struct {
				Data      string `json:"data"`
				SessionID int    `json:"sessionId"`
				Metadata  struct {
					DeviceWidth  int `json:"deviceWidth"`
					DeviceHeight int `json:"deviceHeight"`
				} `json:"metadata"`
			}
			if err := json.Unmarshal(params, &ev); err != nil || ev.Data == "" {
				return
			}
			_, _ = m.backend.SendCDP(context.Background(), opts.CDPSessionID, "Page.screencastFrameAck", map[string]any{
				"sessionId": ev.SessionID,
			})
			raw, err := base64.StdEncoding.DecodeString(ev.Data)
			if err != nil {
				return
			}
			w, h, _ := ImageDimensions(raw)
			if w == 0 {
				w = ev.Metadata.DeviceWidth
			}
			if h == 0 {
				h = ev.Metadata.DeviceHeight
			}
			st.publish(VideoFrame{
				Data:      raw,
				Width:     w,
				Height:    h,
				Timestamp: time.Now().UTC(),
			})
		})

		scParams := map[string]any{
			"format":        cdpFormat,
			"quality":       opts.Quality,
			"everyNthFrame": max(1, 60/max(1, opts.FPS)),
		}
		if maxW > 0 {
			scParams["maxWidth"] = maxW
		}
		if maxH > 0 {
			scParams["maxHeight"] = maxH
		}
		if _, err := m.backend.SendCDP(ctx, opts.CDPSessionID, "Page.startScreencast", scParams); err != nil {
			st.unsubCDP()
			return nil, fmt.Errorf("Page.startScreencast: %w", err)
		}
		st.stopFn = func() {
			_, _ = m.backend.SendCDP(context.Background(), opts.CDPSessionID, "Page.stopScreencast", nil)
		}
		// Seed one immediate frame so static pages or just-connected consumers get a frame without delay.
		go func() {
			sCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			shotParams := map[string]any{"format": cdpFormat, "quality": opts.Quality, "optimizeForSpeed": true}
			if raw, err := m.backend.SendCDP(sCtx, opts.CDPSessionID, "Page.captureScreenshot", shotParams); err == nil {
				var res struct {
					Data string `json:"data"`
				}
				if json.Unmarshal(raw, &res) == nil && res.Data != "" {
					if imgBytes, derr := base64.StdEncoding.DecodeString(res.Data); derr == nil {
						w, h, _ := ImageDimensions(imgBytes)
						st.publish(VideoFrame{Data: imgBytes, Width: w, Height: h, Timestamp: time.Now().UTC()})
					}
				}
			}
		}()
	}

	m.mu.Lock()
	m.videoByID[id] = st
	m.videoByTab[opts.TabID] = st
	m.mu.Unlock()
	return st, nil
}

// ConfigureVideo dynamically updates stream resolution/FPS/bitrate mid-stream without tearing down consumers.
func (m *Manager) ConfigureVideo(ctx context.Context, streamID, resolution string, maxW, maxH, fps, bitrateKbps int) (*VideoStream, error) {
	m.mu.Lock()
	st, ok := m.videoByID[streamID]
	m.mu.Unlock()
	if !ok {
		return nil, fmt.Errorf("video stream %s not found", streamID)
	}

	newW, newH := 0, 0 // Keep the size unless one is given.
	if resolution != "" || maxW > 0 || maxH > 0 {
		var err error
		if newW, newH, err = ResolutionDims(resolution, maxW, maxH, st.ViewportW, st.ViewportH); err != nil {
			return nil, err
		}
	}
	st.mu.Lock()
	if resolution != "" {
		st.Resolution = resolution
	}
	if newW > 0 {
		st.MaxWidth = newW
	}
	if newH > 0 {
		st.MaxHeight = newH
	}
	if fps > 0 {
		st.FPS = fps
	}
	if bitrateKbps > 0 {
		st.BitrateKbps = bitrateKbps
	}
	isNative := st.Native
	cdpSess := st.CDPSessionID
	codec := st.Codec
	qual := st.Quality
	curW, curH, curFPS, curBitrate := st.MaxWidth, st.MaxHeight, st.FPS, st.BitrateKbps
	st.mu.Unlock()

	if isNative && m.backend != nil && m.backend.HasControlBridge() {
		if err := m.backend.ConfigureNativeVideo(ctx, map[string]any{
			"streamId":    streamID,
			"maxWidth":    curW,
			"maxHeight":   curH,
			"fps":         curFPS,
			"bitrateKbps": curBitrate,
		}); err != nil {
			return nil, err
		}
	} else if m.backend != nil {
		_, _ = m.backend.SendCDP(ctx, cdpSess, "Page.stopScreencast", nil)
		cdpFormat := "jpeg"
		if codec == "webp" {
			cdpFormat = "webp"
		}
		scParams := map[string]any{
			"format":        cdpFormat,
			"quality":       qual,
			"everyNthFrame": max(1, 60/max(1, curFPS)),
		}
		if curW > 0 {
			scParams["maxWidth"] = curW
		}
		if curH > 0 {
			scParams["maxHeight"] = curH
		}
		if _, err := m.backend.SendCDP(ctx, cdpSess, "Page.startScreencast", scParams); err != nil {
			return nil, err
		}
	}
	return st, nil
}

// StopVideo stops an active video stream immediately and detaches its capturer.
func (m *Manager) StopVideo(streamID string) bool {
	m.mu.Lock()
	st, ok := m.videoByID[streamID]
	if ok {
		delete(m.videoByID, streamID)
		if cur, exists := m.videoByTab[st.TabID]; exists && cur == st {
			delete(m.videoByTab, st.TabID)
		}
	}
	m.mu.Unlock()
	if ok {
		st.close()
	}
	return ok
}

// StopVideoForTab stops any active video stream on tabID.
func (m *Manager) StopVideoForTab(tabID string) {
	m.mu.Lock()
	st, ok := m.videoByTab[tabID]
	m.mu.Unlock()
	if ok {
		m.StopVideo(st.ID)
	}
}

// StartAudio attaches an on-demand AudioLoopback stream via ControlBridge.
func (m *Manager) StartAudio(ctx context.Context, opts StartAudioOptions) (*AudioStream, error) {
	if m.backend == nil || !m.backend.HasControlBridge() {
		return nil, errors.New("tab audio loopback requires ControlBridge C++ support")
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = "ogg"
	}
	if opts.SampleRate <= 0 {
		opts.SampleRate = 48000
	}
	if opts.Channels <= 0 {
		opts.Channels = 2
	}
	if opts.BitrateKbps <= 0 {
		opts.BitrateKbps = 48
	}

	m.StopAudioForTab(opts.TabID)

	id := fmt.Sprintf("as-%d", m.nextID.Add(1))
	st := &AudioStream{
		ID:              id,
		TabID:           opts.TabID,
		TargetID:        opts.TargetID,
		AgentID:         opts.AgentID,
		Format:          format,
		BitrateKbps:     opts.BitrateKbps,
		SampleRate:      opts.SampleRate,
		Channels:        opts.Channels,
		MuteLocalOutput: opts.MuteLocalOutput,
		subscribers:     make(map[chan AudioChunk]struct{}),
	}

	if _, err := m.backend.StartNativeAudio(ctx, map[string]any{
		"streamId":        id,
		"targetId":        opts.TargetID,
		"format":          format,
		"bitrateKbps":     opts.BitrateKbps,
		"sampleRate":      opts.SampleRate,
		"channels":        opts.Channels,
		"muteLocalOutput": opts.MuteLocalOutput,
	}); err != nil {
		return nil, fmt.Errorf("start native audio loopback: %w", err)
	}
	st.stopFn = func() {
		_ = m.backend.StopNativeAudio(context.Background(), id)
	}

	m.mu.Lock()
	m.audioByID[id] = st
	m.audioByTab[opts.TabID] = st
	m.mu.Unlock()
	return st, nil
}

// StopAudio stops an active audio loopback stream immediately.
func (m *Manager) StopAudio(streamID string) bool {
	m.mu.Lock()
	st, ok := m.audioByID[streamID]
	if ok {
		delete(m.audioByID, streamID)
		if cur, exists := m.audioByTab[st.TabID]; exists && cur == st {
			delete(m.audioByTab, st.TabID)
		}
	}
	m.mu.Unlock()
	if ok {
		st.close()
	}
	return ok
}

// StopAudioForTab stops any active audio stream on tabID.
func (m *Manager) StopAudioForTab(tabID string) {
	m.mu.Lock()
	st, ok := m.audioByTab[tabID]
	m.mu.Unlock()
	if ok {
		m.StopAudio(st.ID)
	}
}

// CaptureAudioClip attaches an on-demand audio loopback stream strictly for duration,
// packages the captured audio as Ogg/Opus or RIFF/WAVE PCM16, and detaches cleanly.
func (m *Manager) CaptureAudioClip(ctx context.Context, opts StartAudioOptions, duration time.Duration) ([]byte, string, float64, error) {
	if duration <= 0 {
		duration = 500 * time.Millisecond
	}
	format := strings.ToLower(strings.TrimSpace(opts.Format))
	if format == "" {
		format = "ogg"
	}
	if format != "ogg" && format != "wav" && format != "pcm16" {
		return nil, "", 0, fmt.Errorf("unsupported audio clip format %q (expected ogg or wav)", opts.Format)
	}
	opts.Format = format

	st, err := m.StartAudio(ctx, opts)
	if err != nil {
		return nil, "", 0, err
	}
	defer m.StopAudio(st.ID)

	ch, unsub := st.subscribe()
	defer unsub()

	timer := time.NewTimer(duration)
	defer timer.Stop()

	var chunks []AudioChunk
	var maxRMS float64
collectLoop:
	for {
		select {
		case <-ctx.Done():
			return nil, "", 0, ctx.Err()
		case <-timer.C:
			break collectLoop
		case c, ok := <-ch:
			if !ok {
				break collectLoop
			}
			chunks = append(chunks, c)
			if c.RMS > maxRMS {
				maxRMS = c.RMS
			}
		}
	}

	if format == "wav" || format == "pcm16" {
		var pcm bytes.Buffer
		for _, c := range chunks {
			pcm.Write(c.Data)
		}
		return EncodeWAV16(pcm.Bytes(), st.SampleRate, st.Channels), "audio/wav", maxRMS, nil
	}

	var ogg bytes.Buffer
	ow := NewOggOpusWriter(&ogg, 0)
	if err := ow.WriteHeaders(uint32(st.SampleRate), uint8(st.Channels)); err != nil {
		return nil, "", 0, err
	}
	for i, c := range chunks {
		if len(c.Data) == 0 {
			continue
		}
		if err := ow.WritePacket(c.Data, 960, i == len(chunks)-1); err != nil {
			return nil, "", 0, err
		}
	}
	return ogg.Bytes(), "audio/ogg", maxRMS, nil
}

// StreamOwner returns the tab of an active video or audio stream and the agent that started it.
func (m *Manager) StreamOwner(streamID string) (tabID, agentID string, ok bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if st, found := m.videoByID[streamID]; found {
		return st.TabID, st.AgentID, true
	}
	if st, found := m.audioByID[streamID]; found {
		return st.TabID, st.AgentID, true
	}
	return "", "", false
}

// StopAllForAgent tears down all active video/audio streams owned by agentID.
func (m *Manager) StopAllForAgent(agentID string) {
	m.mu.RLock()
	var vids, auds []string
	for id, st := range m.videoByID {
		if st.AgentID == agentID {
			vids = append(vids, id)
		}
	}
	for id, st := range m.audioByID {
		if st.AgentID == agentID {
			auds = append(auds, id)
		}
	}
	m.mu.RUnlock()
	for _, id := range vids {
		m.StopVideo(id)
	}
	for _, id := range auds {
		m.StopAudio(id)
	}
}

// PublishNativeVideoFrame delivers an encoded chunk/frame from ControlBridge into the active stream.
func (m *Manager) PublishNativeVideoFrame(streamID string, data []byte, width, height int) {
	m.mu.RLock()
	st := m.videoByID[streamID]
	m.mu.RUnlock()
	if st != nil {
		st.publish(VideoFrame{Data: data, Width: width, Height: height, Timestamp: time.Now().UTC()})
	}
}

// PublishNativeAudioChunk delivers encoded Opus/PCM bytes from ControlBridge into the active stream.
func (m *Manager) PublishNativeAudioChunk(streamID string, data []byte, sampleRate, channels int, rms float64) {
	m.mu.RLock()
	st := m.audioByID[streamID]
	m.mu.RUnlock()
	if st == nil {
		return
	}
	st.mu.Lock()
	defer st.mu.Unlock()
	if st.closed {
		return
	}
	chunk := AudioChunk{Data: data, SampleRate: sampleRate, Channels: channels, RMS: rms}
	for ch := range st.subscribers {
		select {
		case ch <- chunk:
		default:
		}
	}
}

// RegisterRoutes mounts passive HTTP/WS stream endpoints on mux (zero capture when idle).
func (m *Manager) RegisterRoutes(mux *http.ServeMux) {
	mux.HandleFunc("/streams/video/", m.handleVideoStream)
	mux.HandleFunc("/streams/audio/", m.handleAudioStream)
}

func (m *Manager) handleVideoStream(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/streams/video/")
	isMJPEG := false
	isWebM := false
	tabID := rest
	if strings.HasSuffix(rest, "/mjpeg") {
		isMJPEG = true
		tabID = strings.TrimSuffix(rest, "/mjpeg")
	} else if strings.HasSuffix(rest, ".webm") {
		isWebM = true
		tabID = strings.TrimSuffix(rest, ".webm")
	}

	m.mu.RLock()
	st := m.videoByTab[tabID]
	m.mu.RUnlock()
	if st == nil {
		http.Error(w, "no active on-demand video stream for tab; call stream_video_start first", http.StatusNotFound)
		return
	}

	ch, unsub := st.subscribe()
	defer unsub()

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		ws, err := UpgradeWebSocket(w, r)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		for {
			select {
			case <-r.Context().Done():
				return
			case frame, ok := <-ch:
				if !ok {
					return
				}
				if err := ws.WriteBinary(frame.Data); err != nil {
					return
				}
			}
		}
	}

	if isWebM {
		w.Header().Set("Content-Type", "video/webm")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case frame, ok := <-ch:
				if !ok {
					return
				}
				if _, err := w.Write(frame.Data); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
	}

	if isMJPEG || r.Method == http.MethodGet {
		const boundary = "argentumframe"
		w.Header().Set("Content-Type", "multipart/x-mixed-replace; boundary="+boundary)
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)
		if flusher != nil {
			flusher.Flush()
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case frame, ok := <-ch:
				if !ok {
					return
				}
				ct := "image/jpeg"
				if len(frame.Data) >= 12 && string(frame.Data[0:4]) == "RIFF" && string(frame.Data[8:12]) == "WEBP" {
					ct = "image/webp"
				}
				hdr := "--" + boundary + "\r\nContent-Type: " + ct + "\r\nContent-Length: " + strconv.Itoa(len(frame.Data)) + "\r\n\r\n"
				if _, err := w.Write([]byte(hdr)); err != nil {
					return
				}
				if _, err := w.Write(frame.Data); err != nil {
					return
				}
				if _, err := w.Write([]byte("\r\n")); err != nil {
					return
				}
				if flusher != nil {
					flusher.Flush()
				}
			}
		}
	}
}

func (m *Manager) handleAudioStream(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/streams/audio/")
	tabID := rest
	for _, ext := range []string{".ogg", ".wav", ".webm", ".pcm16"} {
		tabID = strings.TrimSuffix(tabID, ext)
	}

	m.mu.RLock()
	st := m.audioByTab[tabID]
	m.mu.RUnlock()
	if st == nil {
		http.Error(w, "no active on-demand audio stream for tab; call stream_audio_start first", http.StatusNotFound)
		return
	}

	ch, unsub := st.subscribe()
	defer unsub()

	if strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		ws, err := UpgradeWebSocket(w, r)
		if err != nil {
			return
		}
		defer func() { _ = ws.Close() }()
		for {
			select {
			case <-r.Context().Done():
				return
			case chunk, ok := <-ch:
				if !ok {
					return
				}
				if err := ws.WriteBinary(chunk.Data); err != nil {
					return
				}
			}
		}
	}

	ct := "audio/ogg"
	switch {
	case st.Format == "wav", st.Format == "pcm16":
		ct = "audio/wav"
	case st.Format == "webm":
		ct = "audio/webm"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	flusher, _ := w.(http.Flusher)
	if flusher != nil {
		flusher.Flush()
	}

	var oggWriter *OggOpusWriter
	if ct == "audio/wav" {
		if _, err := w.Write(wavStreamHeader(st.SampleRate, st.Channels)); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}
	if ct == "audio/ogg" {
		oggWriter = NewOggOpusWriter(w, 0)
		if err := oggWriter.WriteHeaders(uint32(st.SampleRate), uint8(st.Channels)); err != nil {
			return
		}
		if flusher != nil {
			flusher.Flush()
		}
	}

	for {
		select {
		case <-r.Context().Done():
			return
		case chunk, ok := <-ch:
			if !ok {
				return
			}
			if oggWriter != nil {
				if err := oggWriter.WritePacket(chunk.Data, 960, false); err != nil {
					return
				}
			} else if _, err := w.Write(chunk.Data); err != nil {
				return
			}
			if flusher != nil {
				flusher.Flush()
			}
		}
	}
}
