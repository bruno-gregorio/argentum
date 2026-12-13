package cdp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"sync"
	"testing"
	"time"
)

func TestPipeTransportFramingAndEvents(t *testing.T) {
	parentToChildR, parentToChildW := io.Pipe()
	childToParentR, childToParentW := io.Pipe()

	browser := NewBrowserFromPipe(childToParentR, parentToChildW, nil, "")
	defer func() { _ = browser.Close() }()

	var (
		mu     sync.Mutex
		events []string
	)
	unsub := browser.AddEventHandler(func(method, sessionID string, params json.RawMessage) {
		mu.Lock()
		events = append(events, method+":"+sessionID+":"+string(params))
		mu.Unlock()
	})
	defer unsub()

	// Simulated Chromium CDP pipe peer.
	go func() {
		br := bufio.NewReader(parentToChildR)
		for {
			frame, err := br.ReadBytes(0)
			if err != nil {
				return
			}
			frame = frame[:len(frame)-1]
			var req cdpRequest
			if err := json.Unmarshal(frame, &req); err != nil {
				return
			}
			// Emit an asynchronous event first, then the RPC response.
			evt := []byte(`{"method":"Page.javascriptDialogOpening","sessionId":"s1","params":{"message":"hi"}}` + "\x00")
			_, _ = childToParentW.Write(evt)

			resp, _ := json.Marshal(cdpResponse{
				ID:     req.ID,
				Result: json.RawMessage(`{"product":"Argentum/1.0"}`),
			})
			_, _ = childToParentW.Write(append(resp, 0))
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	res, err := browser.Send(ctx, "", "Browser.getVersion", nil)
	if err != nil {
		t.Fatalf("Send failed: %v", err)
	}
	if string(res) != `{"product":"Argentum/1.0"}` {
		t.Fatalf("unexpected result: %s", string(res))
	}

	mu.Lock()
	gotEvents := len(events)
	mu.Unlock()
	if gotEvents == 0 {
		t.Fatal("expected at least one asynchronous event")
	}
}
