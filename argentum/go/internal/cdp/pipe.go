package cdp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sync"
	"time"
)

type pipeConn struct {
	r       io.ReadCloser
	w       io.WriteCloser
	br      *bufio.Reader
	writeMu sync.Mutex
	closeMu sync.Mutex
	closed  bool
}

func newPipeConn(r io.ReadCloser, w io.WriteCloser) *pipeConn {
	return &pipeConn{
		r:  r,
		w:  w,
		br: bufio.NewReaderSize(r, 256*1024),
	}
}

func (p *pipeConn) WriteText(payload []byte) error {
	p.writeMu.Lock()
	defer p.writeMu.Unlock()

	p.closeMu.Lock()
	closed := p.closed
	p.closeMu.Unlock()
	if closed {
		return ErrClosed
	}

	frame := make([]byte, len(payload)+1)
	copy(frame, payload)
	frame[len(payload)] = 0
	for len(frame) > 0 {
		n, err := p.w.Write(frame)
		if err != nil {
			return err
		}
		frame = frame[n:]
	}
	return nil
}

func (p *pipeConn) ReadMessage() ([]byte, error) {
	msg, err := p.br.ReadBytes(0)
	if err != nil {
		if len(msg) > 0 && errors.Is(err, io.EOF) {
			return msg, nil
		}
		return nil, err
	}
	if len(msg) > 0 && msg[len(msg)-1] == 0 {
		msg = msg[:len(msg)-1]
	}
	return msg, nil
}

func (p *pipeConn) Close() error {
	p.closeMu.Lock()
	if p.closed {
		p.closeMu.Unlock()
		return nil
	}
	p.closed = true
	p.closeMu.Unlock()

	errW := p.w.Close()
	errR := p.r.Close()
	if errW != nil {
		return errW
	}
	return errR
}

// NewBrowserFromPipe wraps pre-opened null-delimited CDP pipe descriptors in a Browser.
// When cmd is nil, Close() only tears down the pipe transport without killing a parent-supervised process.
func NewBrowserFromPipe(r io.ReadCloser, w io.WriteCloser, cmd *exec.Cmd, userDataDir string) *Browser {
	b := &Browser{
		cmd:           cmd,
		userDataDir:   userDataDir,
		conn:          newPipeConn(r, w),
		pending:       make(map[int64]chan cdpResponse),
		eventHandlers: make(map[int64]EventHandler),
		doneCh:        make(chan struct{}),
	}
	go b.readLoop()
	return b
}

// LaunchPipe starts the browser binary with --remote-debugging-pipe (inherited FDs 3/4)
// and no open debugging TCP port.
func LaunchPipe(ctx context.Context, opts LaunchOptions) (*Browser, error) {
	if opts.BinaryPath == "" {
		return nil, errors.New("BinaryPath is required")
	}
	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = 20 * time.Second
	}

	userDataDir, err := os.MkdirTemp("", "argentum-cdp-pipe-*")
	if err != nil {
		return nil, fmt.Errorf("create temp user-data-dir: %w", err)
	}

	toChromeR, toChromeW, err := os.Pipe()
	if err != nil {
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("create to-chrome pipe: %w", err)
	}
	fromChromeR, fromChromeW, err := os.Pipe()
	if err != nil {
		_ = toChromeR.Close()
		_ = toChromeW.Close()
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("create from-chrome pipe: %w", err)
	}

	args := []string{
		"--remote-debugging-pipe",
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
	// FD 3 = Chromium reads commands; FD 4 = Chromium writes responses/events.
	cmd.ExtraFiles = []*os.File{toChromeR, fromChromeW}

	if err := cmd.Start(); err != nil {
		_ = toChromeR.Close()
		_ = toChromeW.Close()
		_ = fromChromeR.Close()
		_ = fromChromeW.Close()
		_ = os.RemoveAll(userDataDir)
		return nil, fmt.Errorf("start browser %s: %w", opts.BinaryPath, err)
	}

	// Close child ends in parent so EOF propagates cleanly on exit.
	_ = toChromeR.Close()
	_ = fromChromeW.Close()

	b := NewBrowserFromPipe(fromChromeR, toChromeW, cmd, userDataDir)
	pingCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if _, err := b.Send(pingCtx, "", "Browser.getVersion", nil); err != nil {
		_ = b.Close()
		return nil, fmt.Errorf("verify CDP pipe: %w", err)
	}
	return b, nil
}
