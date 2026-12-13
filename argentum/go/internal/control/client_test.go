package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"net"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

func TestControlClientUnavailableNilSafe(t *testing.T) {
	var c *Client
	if c.Available() {
		t.Fatal("nil client should not be available")
	}
	err := c.SetTabMuted(context.Background(), "t1", true)
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("expected ErrUnavailable, got %v", err)
	}
}

func TestControlClientRoundTripAndEvents(t *testing.T) {
	sockPath := filepath.Join(t.TempDir(), "control.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	defer func() { _ = ln.Close() }()

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()

		scanner := bufio.NewScanner(conn)
		for scanner.Scan() {
			var req rpcMessage
			if err := json.Unmarshal(scanner.Bytes(), &req); err != nil {
				continue
			}
			_, _ = conn.Write([]byte(`{"method":"tab.audioChanged","params":{"target_id":"t1","muted":true}}` + "\n"))
			resp, _ := json.Marshal(rpcMessage{
				ID:     req.ID,
				Result: json.RawMessage(`{"target_id":"t1","muted":true,"audible":false}`),
			})
			_, _ = conn.Write(append(resp, '\n'))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	client, err := Dial(ctx, sockPath)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	defer func() { _ = client.Close() }()

	var (
		mu   sync.Mutex
		evts []string
	)
	unsub := client.OnEvent(func(method string, params json.RawMessage) {
		mu.Lock()
		evts = append(evts, method)
		mu.Unlock()
	})
	defer unsub()

	st, err := client.GetTabAudioState(ctx, "t1")
	if err != nil {
		t.Fatalf("GetTabAudioState: %v", err)
	}
	if st.TargetID != "t1" || !st.Muted {
		t.Fatalf("unexpected state: %+v", st)
	}

	mu.Lock()
	gotEvts := len(evts)
	mu.Unlock()
	if gotEvts == 0 {
		t.Fatal("expected push event from control socket")
	}
}
