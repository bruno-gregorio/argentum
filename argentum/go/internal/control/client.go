package control

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"sync"
	"sync/atomic"
	"time"
)

// ErrUnavailable is returned when the C++ ControlBridge socket is not connected.
var ErrUnavailable = errors.New("argentum ControlBridge unavailable")

// EventHandler receives push events emitted by C++ ControlBridge.
type EventHandler func(method string, params json.RawMessage)

type rpcRequest struct {
	ID     int64  `json:"id"`
	Method string `json:"method"`
	Params any    `json:"params,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	return fmt.Sprintf("control error %d: %s", e.Code, e.Message)
}

type rpcMessage struct {
	ID     int64           `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

// Client speaks NDJSON JSON-RPC over a Unix domain socket to C++ argentum::ControlBridge.
// A nil Client is safe to call and reports Available() == false.
type Client struct {
	socketPath string
	conn       net.Conn
	writeMu    sync.Mutex
	nextID     atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan rpcMessage

	eventMu       sync.RWMutex
	nextEventID   int64
	eventHandlers map[int64]EventHandler

	doneCh  chan struct{}
	closeMu sync.Mutex
	closed  bool
}

// Dial connects to the C++ ControlBridge Unix socket at socketPath.
func Dial(ctx context.Context, socketPath string) (*Client, error) {
	if socketPath == "" {
		return nil, ErrUnavailable
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", socketPath)
	if err != nil {
		return nil, fmt.Errorf("dial control socket %s: %w", socketPath, err)
	}
	c := &Client{
		socketPath:    socketPath,
		conn:          conn,
		pending:       make(map[int64]chan rpcMessage),
		eventHandlers: make(map[int64]EventHandler),
		doneCh:        make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// Available reports whether the ControlBridge connection is active.
func (c *Client) Available() bool {
	if c == nil || c.conn == nil {
		return false
	}
	select {
	case <-c.doneCh:
		return false
	default:
		return true
	}
}

// OnEvent registers a listener for push notifications from ControlBridge.
func (c *Client) OnEvent(fn EventHandler) func() {
	if c == nil || fn == nil {
		return func() {}
	}
	c.eventMu.Lock()
	c.nextEventID++
	id := c.nextEventID
	c.eventHandlers[id] = fn
	c.eventMu.Unlock()

	return func() {
		c.eventMu.Lock()
		delete(c.eventHandlers, id)
		c.eventMu.Unlock()
	}
}

// Close closes the underlying Unix socket connection.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.closeMu.Lock()
	if c.closed {
		c.closeMu.Unlock()
		return nil
	}
	c.closed = true
	c.closeMu.Unlock()
	if c.conn != nil {
		return c.conn.Close()
	}
	return nil
}

func (c *Client) readLoop() {
	defer close(c.doneCh)
	scanner := bufio.NewScanner(c.conn)
	scanner.Buffer(make([]byte, 64*1024), 32*1024*1024)
	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var msg rpcMessage
		if err := json.Unmarshal(line, &msg); err != nil {
			continue
		}
		if msg.ID == 0 {
			if msg.Method != "" {
				c.dispatchEvent(msg.Method, msg.Params)
			}
			continue
		}
		c.pendingMu.Lock()
		ch, ok := c.pending[msg.ID]
		if ok {
			delete(c.pending, msg.ID)
		}
		c.pendingMu.Unlock()
		if ok {
			ch <- msg
		}
	}
	c.failPending(errors.New("control socket closed"))
}

func (c *Client) dispatchEvent(method string, params json.RawMessage) {
	c.eventMu.RLock()
	handlers := make([]EventHandler, 0, len(c.eventHandlers))
	for _, h := range c.eventHandlers {
		handlers = append(handlers, h)
	}
	c.eventMu.RUnlock()
	for _, h := range handlers {
		h(method, params)
	}
}

func (c *Client) failPending(err error) {
	c.pendingMu.Lock()
	defer c.pendingMu.Unlock()
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- rpcMessage{
			ID:    id,
			Error: &rpcError{Code: -1, Message: err.Error()},
		}
	}
}

// Call invokes a JSON-RPC method on ControlBridge.
func (c *Client) Call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if !c.Available() {
		return nil, ErrUnavailable
	}
	id := c.nextID.Add(1)
	ch := make(chan rpcMessage, 1)

	c.pendingMu.Lock()
	c.pending[id] = ch
	c.pendingMu.Unlock()

	payload, err := json.Marshal(rpcRequest{ID: id, Method: method, Params: params})
	if err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, err
	}
	payload = append(payload, '\n')

	c.writeMu.Lock()
	_, werr := c.conn.Write(payload)
	c.writeMu.Unlock()
	if werr != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, werr
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	case <-c.doneCh:
		return nil, ErrUnavailable
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

// TabAudioState describes a tab's mute and audibility state.
type TabAudioState struct {
	TargetID string `json:"target_id"`
	Muted    bool   `json:"muted"`
	Audible  bool   `json:"audible"`
}

// CapturerStats reports active native media capturer counts inside Chromium.
type CapturerStats struct {
	VideoCapturers int `json:"video_capturers"`
	AudioCapturers int `json:"audio_capturers"`
}

func (c *Client) SetTabMuted(ctx context.Context, targetID string, muted bool) error {
	_, err := c.Call(ctx, "tab.setMuted", map[string]any{"targetId": targetID, "muted": muted})
	return err
}

// SetAgentControlled sends a tab's browser-level file permission prompts to this client instead of
// showing them in the window.
func (c *Client) SetAgentControlled(ctx context.Context, targetID string) error {
	_, err := c.Call(ctx, "tab.setAgentControlled", map[string]any{"targetId": targetID})
	return err
}

func (c *Client) GetTabAudioState(ctx context.Context, targetID string) (TabAudioState, error) {
	raw, err := c.Call(ctx, "tab.getAudioState", map[string]any{"targetId": targetID})
	if err != nil {
		return TabAudioState{}, err
	}
	var st TabAudioState
	if err := json.Unmarshal(raw, &st); err != nil {
		return TabAudioState{}, err
	}
	return st, nil
}

func (c *Client) SyncTabGroup(ctx context.Context, targetIDs []string, title string, color string) error {
	_, err := c.Call(ctx, "tab.syncGroup", map[string]any{
		"targetIds": targetIDs,
		"title":     title,
		"color":     color,
	})
	return err
}

func (c *Client) ExecuteInIsolatedWorld(ctx context.Context, targetID, expr string) (json.RawMessage, error) {
	return c.Call(ctx, "page.executeIsolatedWorld", map[string]any{
		"targetId":   targetID,
		"expression": expr,
	})
}

func (c *Client) DispatchRelativeMouseMove(ctx context.Context, targetID string, dx, dy float64) error {
	_, err := c.Call(ctx, "input.relativeMouseMove", map[string]any{
		"targetId": targetID,
		"dx":       dx,
		"dy":       dy,
	})
	return err
}

// CaptureScreenshot captures the native tab surface bitmap in Chromium without mutating
// page/viewport geometry, then resizes (if maxW/maxH are exceeded) and encodes off the UI thread.
func (c *Client) CaptureScreenshot(ctx context.Context, targetID, format string, quality, maxW, maxH int, optimizeForSpeed bool) ([]byte, int, int, error) {
	raw, err := c.Call(ctx, "page.captureScreenshot", map[string]any{
		"targetId":         targetID,
		"format":           format,
		"quality":          quality,
		"maxWidth":         maxW,
		"maxHeight":        maxH,
		"optimizeForSpeed": optimizeForSpeed,
	})
	if err != nil {
		return nil, 0, 0, err
	}
	var res struct {
		Data   string `json:"data"`
		Width  int    `json:"width"`
		Height int    `json:"height"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, 0, 0, err
	}
	if res.Data == "" {
		return nil, 0, 0, errors.New("empty ControlBridge screenshot data")
	}
	imgBytes, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return nil, 0, 0, err
	}
	return imgBytes, res.Width, res.Height, nil
}

func (c *Client) StartVideoCapture(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	return c.Call(ctx, "media.startVideoCapture", params)
}

func (c *Client) ConfigureVideoCapture(ctx context.Context, params map[string]any) error {
	_, err := c.Call(ctx, "media.configureVideoCapture", params)
	return err
}

func (c *Client) StopVideoCapture(ctx context.Context, streamID string) error {
	_, err := c.Call(ctx, "media.stopVideoCapture", map[string]any{"streamId": streamID})
	return err
}

func (c *Client) StartAudioLoopback(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	return c.Call(ctx, "media.startAudioLoopback", params)
}

func (c *Client) StopAudioLoopback(ctx context.Context, streamID string) error {
	_, err := c.Call(ctx, "media.stopAudioLoopback", map[string]any{"streamId": streamID})
	return err
}

func (c *Client) ActiveCapturerStats(ctx context.Context) (CapturerStats, error) {
	raw, err := c.Call(ctx, "media.capturerStats", nil)
	if err != nil {
		return CapturerStats{}, err
	}
	var st CapturerStats
	if err := json.Unmarshal(raw, &st); err != nil {
		return CapturerStats{}, err
	}
	return st, nil
}

// WaitUntilReady polls Dial until the ControlBridge socket accepts connections or ctx expires.
func WaitUntilReady(ctx context.Context, socketPath string, interval time.Duration) (*Client, error) {
	if socketPath == "" {
		return nil, ErrUnavailable
	}
	if interval <= 0 {
		interval = 25 * time.Millisecond
	}
	for {
		c, err := Dial(ctx, socketPath)
		if err == nil {
			return c, nil
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(interval):
		}
	}
}
