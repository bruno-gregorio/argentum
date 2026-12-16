package cdp

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type cdpTransport interface {
	WriteText(payload []byte) error
	ReadMessage() ([]byte, error)
	Close() error
}

var devToolsURLRe = regexp.MustCompile(`DevTools listening on (ws://\S+)`)

// LaunchOptions configures launching an Argentum/Chromium instance for CDP control.
type LaunchOptions struct {
	BinaryPath       string
	ExtraArgs        []string
	Env              []string
	Headless         bool
	EnableAutomation bool
	Timeout          time.Duration
}

// Browser represents a launched Chromium process connected via CDP.
type Browser struct {
	cmd         *exec.Cmd
	userDataDir string
	conn        cdpTransport
	nextID      atomic.Int64

	pendingMu sync.Mutex
	pending   map[int64]chan cdpResponse

	eventMu       sync.RWMutex
	nextEventID   int64
	eventHandlers map[int64]EventHandler

	doneCh   chan struct{}
	closeErr error
	closeMu  sync.Mutex
	closed   bool
}

// EventHandler receives CDP events emitted asynchronously by the browser.
type EventHandler func(method, sessionID string, params json.RawMessage)

// Page represents an attached target session within Browser.
type Page struct {
	browser   *Browser
	targetID  string
	sessionID string
}

type cdpRequest struct {
	ID        int64  `json:"id"`
	Method    string `json:"method"`
	Params    any    `json:"params,omitempty"`
	SessionID string `json:"sessionId,omitempty"`
}

type cdpResponse struct {
	ID        int64           `json:"id"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *cdpError) Error() string {
	return fmt.Sprintf("cdp error %d: %s", e.Code, e.Message)
}

// Launch starts the browser binary, waits for its DevTools WebSocket URL, and connects.
func Launch(ctx context.Context, opts LaunchOptions) (*Browser, error) {
	if opts.BinaryPath == "" {
		return nil, errors.New("BinaryPath is required")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	userDataDir, err := os.MkdirTemp("", "argentum-cdp-*")
	if err != nil {
		return nil, fmt.Errorf("create temp user-data-dir: %w", err)
	}

	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + userDataDir,
		"--no-sandbox",
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-networking",
		"--disable-component-update",
		"--disable-sync",
	}
	if opts.Headless {
		args = append(args, "--headless=new")
	}
	if opts.EnableAutomation {
		args = append(args, "--enable-automation")
	}
	args = append(args, opts.ExtraArgs...)
	args = append(args, "about:blank")

	cmd := exec.Command(opts.BinaryPath, args...)
	if len(opts.Env) > 0 {
		cmd.Env = append(os.Environ(), opts.Env...)
	}

	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("stderr pipe: %w", err)
	}
	cmd.Stdout = nil

	if err := cmd.Start(); err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("start browser %s: %w", opts.BinaryPath, err)
	}

	wsURLCh := make(chan string, 1)
	stderrLines := make([]string, 0, 32)
	var stderrMu sync.Mutex

	go func() {
		scanner := bufio.NewScanner(stderr)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		sent := false
		for scanner.Scan() {
			line := scanner.Text()
			stderrMu.Lock()
			if len(stderrLines) < 64 {
				stderrLines = append(stderrLines, line)
			}
			stderrMu.Unlock()
			if !sent {
				if m := devToolsURLRe.FindStringSubmatch(line); len(m) == 2 {
					sent = true
					wsURLCh <- m[1]
				}
			}
		}
		if !sent {
			close(wsURLCh)
		}
	}()

	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	var wsURL string
	select {
	case u, ok := <-wsURLCh:
		if !ok || u == "" {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
			_ = os.RemoveAll(userDataDir)
			stderrMu.Lock()
			tail := strings.Join(stderrLines, "\n")
			stderrMu.Unlock()
			return nil, fmt.Errorf("browser exited before DevTools WS URL appeared:\n%s", tail)
		}
		wsURL = u
	case <-waitCtx.Done():
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = os.RemoveAll(userDataDir)
		stderrMu.Lock()
		tail := strings.Join(stderrLines, "\n")
		stderrMu.Unlock()
		return nil, fmt.Errorf("timed out waiting for DevTools WS URL (%v):\n%s", waitCtx.Err(), tail)
	}

	ws, err := dialWS(wsURL, timeout)
	if err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		_ = os.RemoveAll(userDataDir)
		return nil, err
	}

	b := &Browser{
		cmd:           cmd,
		userDataDir:   userDataDir,
		conn:          ws,
		pending:       make(map[int64]chan cdpResponse),
		eventHandlers: make(map[int64]EventHandler),
		doneCh:        make(chan struct{}),
	}
	go b.readLoop()
	return b, nil
}

// AddEventHandler registers an asynchronous CDP event listener and returns an unsubscribe function.
func (b *Browser) AddEventHandler(fn EventHandler) func() {
	if fn == nil {
		return func() {}
	}
	b.eventMu.Lock()
	b.nextEventID++
	id := b.nextEventID
	if b.eventHandlers == nil {
		b.eventHandlers = make(map[int64]EventHandler)
	}
	b.eventHandlers[id] = fn
	b.eventMu.Unlock()

	return func() {
		b.eventMu.Lock()
		delete(b.eventHandlers, id)
		b.eventMu.Unlock()
	}
}

// Done returns a channel closed when the browser CDP transport terminates.
func (b *Browser) Done() <-chan struct{} {
	return b.doneCh
}

// UserDataDir returns the profile directory associated with this browser, if any.
func (b *Browser) UserDataDir() string {
	return b.userDataDir
}

func (b *Browser) dispatchEvent(method, sessionID string, params json.RawMessage) {
	b.eventMu.RLock()
	if len(b.eventHandlers) == 0 {
		b.eventMu.RUnlock()
		return
	}
	handlers := make([]EventHandler, 0, len(b.eventHandlers))
	for _, h := range b.eventHandlers {
		handlers = append(handlers, h)
	}
	b.eventMu.RUnlock()

	for _, h := range handlers {
		h(method, sessionID, params)
	}
}

func (b *Browser) readLoop() {
	defer close(b.doneCh)
	for {
		msg, err := b.conn.ReadMessage()
		if err != nil {
			b.failAllPending(err)
			return
		}
		var resp cdpResponse
		if err := json.Unmarshal(msg, &resp); err != nil {
			continue
		}
		if resp.ID == 0 {
			if resp.Method != "" {
				b.dispatchEvent(resp.Method, resp.SessionID, resp.Params)
			}
			continue
		}
		b.pendingMu.Lock()
		ch, ok := b.pending[resp.ID]
		if ok {
			delete(b.pending, resp.ID)
		}
		b.pendingMu.Unlock()
		if ok {
			ch <- resp
		}
	}
}

func (b *Browser) failAllPending(err error) {
	b.pendingMu.Lock()
	defer b.pendingMu.Unlock()
	for id, ch := range b.pending {
		delete(b.pending, id)
		ch <- cdpResponse{
			ID: id,
			Error: &cdpError{
				Code:    -1,
				Message: err.Error(),
			},
		}
	}
}

// Close closes the CDP WebSocket, terminates the browser process, and cleans up user-data-dir.
func (b *Browser) Close() error {
	b.closeMu.Lock()
	if b.closed {
		err := b.closeErr
		b.closeMu.Unlock()
		return err
	}
	b.closed = true
	b.closeMu.Unlock()

	closeCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	_, _ = b.Send(closeCtx, "", "Browser.close", nil)
	cancel()
	if b.conn != nil {
		_ = b.conn.Close()
	}

	if b.cmd != nil {
		doneWait := make(chan error, 1)
		go func() {
			doneWait <- b.cmd.Wait()
		}()

		select {
		case <-doneWait:
		case <-time.After(3 * time.Second):
			if b.cmd.Process != nil {
				_ = b.cmd.Process.Kill()
			}
			<-doneWait
		}
	}

	var err error
	if b.userDataDir != "" {
		err = os.RemoveAll(b.userDataDir)
	}
	b.closeMu.Lock()
	b.closeErr = err
	b.closeMu.Unlock()
	return err
}

// Send issues a CDP command and waits for its response.
func (b *Browser) Send(ctx context.Context, sessionID, method string, params any) (json.RawMessage, error) {
	id := b.nextID.Add(1)
	ch := make(chan cdpResponse, 1)

	b.pendingMu.Lock()
	b.pending[id] = ch
	b.pendingMu.Unlock()

	req := cdpRequest{
		ID:        id,
		Method:    method,
		Params:    params,
		SessionID: sessionID,
	}
	payload, err := json.Marshal(req)
	if err != nil {
		b.pendingMu.Lock()
		delete(b.pending, id)
		b.pendingMu.Unlock()
		return nil, err
	}

	if err := b.conn.WriteText(payload); err != nil {
		b.pendingMu.Lock()
		delete(b.pending, id)
		b.pendingMu.Unlock()
		return nil, err
	}

	select {
	case resp := <-ch:
		if resp.Error != nil {
			return nil, resp.Error
		}
		return resp.Result, nil
	case <-b.doneCh:
		return nil, errors.New("browser connection closed")
	case <-ctx.Done():
		b.pendingMu.Lock()
		delete(b.pending, id)
		b.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

// GrantPermissions grants browser permissions (e.g. "geolocation") for an origin.
func (b *Browser) GrantPermissions(ctx context.Context, origin string, permissions []string) error {
	_, err := b.Send(ctx, "", "Browser.grantPermissions", map[string]any{
		"origin":      origin,
		"permissions": permissions,
	})
	return err
}

// NewPage creates and attaches to a new browser page target.
// When enableRuntime is true, Runtime.enable is sent (matching Playwright/Puppeteer behavior).
func (b *Browser) NewPage(ctx context.Context, enableRuntime bool) (*Page, error) {
	return b.createAndAttachPage(ctx, map[string]any{
		"url": "about:blank",
	}, enableRuntime)
}

// NewPageInNewWindow creates and attaches to a new browser page target in a separate window.
func (b *Browser) NewPageInNewWindow(ctx context.Context, enableRuntime bool) (*Page, error) {
	return b.createAndAttachPage(ctx, map[string]any{
		"url":       "about:blank",
		"newWindow": true,
	}, enableRuntime)
}

func (b *Browser) createAndAttachPage(ctx context.Context, createParams map[string]any, enableRuntime bool) (*Page, error) {
	rawTarget, err := b.Send(ctx, "", "Target.createTarget", createParams)
	if err != nil {
		return nil, fmt.Errorf("Target.createTarget: %w", err)
	}
	var targetRes struct {
		TargetID string `json:"targetId"`
	}
	if err := json.Unmarshal(rawTarget, &targetRes); err != nil {
		return nil, err
	}

	rawAttach, err := b.Send(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetRes.TargetID,
		"flatten":  true,
	})
	if err != nil {
		return nil, fmt.Errorf("Target.attachToTarget: %w", err)
	}
	var attachRes struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(rawAttach, &attachRes); err != nil {
		return nil, err
	}

	p := &Page{
		browser:   b,
		targetID:  targetRes.TargetID,
		sessionID: attachRes.SessionID,
	}

	if _, err := b.Send(ctx, p.sessionID, "Page.enable", nil); err != nil {
		return nil, fmt.Errorf("Page.enable: %w", err)
	}
	if enableRuntime {
		if _, err := b.Send(ctx, p.sessionID, "Runtime.enable", nil); err != nil {
			return nil, fmt.Errorf("Runtime.enable: %w", err)
		}
	}

	return p, nil
}

// ActivateTarget activates the specified targetId at the browser level.
func (b *Browser) ActivateTarget(ctx context.Context, targetID string) error {
	_, err := b.Send(ctx, "", "Target.activateTarget", map[string]any{
		"targetId": targetID,
	})
	return err
}

// TargetID returns the CDP target ID associated with the page.
func (p *Page) TargetID() string {
	return p.targetID
}

// SessionID returns the flattened CDP session ID associated with the page.
func (p *Page) SessionID() string {
	return p.sessionID
}

// Evaluate runs a JavaScript expression (awaiting Promises) and returns its serialized JSON value.
func (p *Page) Evaluate(ctx context.Context, expr string) (json.RawMessage, error) {
	raw, err := p.browser.Send(ctx, p.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
	})
	if err != nil {
		return nil, err
	}
	var evalRes struct {
		Result struct {
			Type  string          `json:"type"`
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails any `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &evalRes); err != nil {
		return nil, fmt.Errorf("decode Runtime.evaluate response: %w", err)
	}
	if evalRes.ExceptionDetails != nil {
		b, _ := json.Marshal(evalRes.ExceptionDetails)
		return nil, fmt.Errorf("js exception: %s", string(b))
	}
	return evalRes.Result.Value, nil
}

// BringToFront calls CDP Page.bringToFront on the page.
func (p *Page) BringToFront(ctx context.Context) error {
	_, err := p.browser.Send(ctx, p.sessionID, "Page.bringToFront", nil)
	return err
}

// CaptureScreenshot captures a PNG screenshot of the page via CDP Page.captureScreenshot.
func (p *Page) CaptureScreenshot(ctx context.Context) ([]byte, error) {
	raw, err := p.browser.Send(ctx, p.sessionID, "Page.captureScreenshot", map[string]any{
		"format": "png",
	})
	if err != nil {
		return nil, err
	}
	var res struct {
		Data string `json:"data"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("decode Page.captureScreenshot response: %w", err)
	}
	if res.Data == "" {
		return nil, errors.New("empty screenshot data")
	}
	return base64.StdEncoding.DecodeString(res.Data)
}

// DispatchClick dispatches a left mouse click at viewport coordinates (x, y).
func (p *Page) DispatchClick(ctx context.Context, x, y float64) error {
	for _, typ := range []string{"mousePressed", "mouseReleased"} {
		_, err := p.browser.Send(ctx, p.sessionID, "Input.dispatchMouseEvent", map[string]any{
			"type":       typ,
			"x":          x,
			"y":          y,
			"button":     "left",
			"clickCount": 1,
		})
		if err != nil {
			return fmt.Errorf("Input.dispatchMouseEvent(%s): %w", typ, err)
		}
	}
	return nil
}

// DispatchText sends text to the focused element via CDP Input.insertText.
func (p *Page) DispatchText(ctx context.Context, text string) error {
	_, err := p.browser.Send(ctx, p.sessionID, "Input.insertText", map[string]any{
		"text": text,
	})
	return err
}

// Navigate navigates the page to targetURL.
func (p *Page) Navigate(ctx context.Context, targetURL string) error {
	raw, err := p.browser.Send(ctx, p.sessionID, "Page.navigate", map[string]any{
		"url": targetURL,
	})
	if err != nil {
		return fmt.Errorf("Page.navigate: %w", err)
	}
	var navRes struct {
		ErrorText string `json:"errorText"`
	}
	if err := json.Unmarshal(raw, &navRes); err == nil && navRes.ErrorText != "" {
		return fmt.Errorf("navigation failed: %s", navRes.ErrorText)
	}
	return nil
}

// WaitForDetectionResult polls Runtime.evaluate until window.__DETECTION_RESULT__.done === true.
func (p *Page) WaitForDetectionResult(ctx context.Context, timeout time.Duration) (json.RawMessage, error) {
	deadline := time.Now().Add(timeout)
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()

	expr := `(() => {
		const r = window.__DETECTION_RESULT__;
		if (!r || !r.done) return null;
		return r;
	})()`

	for {
		evalCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		raw, err := p.browser.Send(evalCtx, p.sessionID, "Runtime.evaluate", map[string]any{
			"expression":    expr,
			"awaitPromise":  false,
			"returnByValue": true,
		})
		cancel()

		if err == nil {
			var evalRes struct {
				Result struct {
					Type  string          `json:"type"`
					Value json.RawMessage `json:"value"`
				} `json:"result"`
				ExceptionDetails any `json:"exceptionDetails"`
			}
			if json.Unmarshal(raw, &evalRes) == nil &&
				evalRes.ExceptionDetails == nil &&
				len(evalRes.Result.Value) > 0 &&
				string(evalRes.Result.Value) != "null" {
				return evalRes.Result.Value, nil
			}
		}

		if time.Now().After(deadline) {
			return nil, fmt.Errorf("timed out after %s waiting for window.__DETECTION_RESULT__", timeout)
		}

		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
}
