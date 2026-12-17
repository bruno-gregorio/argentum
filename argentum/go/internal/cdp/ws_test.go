package cdp

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestWebSocketClientFraming(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()

	serverErr := make(chan error, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			serverErr <- err
			return
		}
		defer conn.Close()

		br := bufio.NewReader(conn)
		req, err := http.ReadRequest(br)
		if err != nil {
			serverErr <- err
			return
		}
		key := req.Header.Get("Sec-WebSocket-Key")
		accept := computeAcceptKey(key)

		resp := "HTTP/1.1 101 Switching Protocols\r\n" +
			"Upgrade: websocket\r\n" +
			"Connection: Upgrade\r\n" +
			"Sec-WebSocket-Accept: " + accept + "\r\n\r\n"
		if _, err := io.WriteString(conn, resp); err != nil {
			serverErr <- err
			return
		}

		// Read 3 client frames (small, medium >125, large >65535) and verify masking.
		for i := 0; i < 3; i++ {
			payload, err := readServerMaskedFrame(br)
			if err != nil {
				serverErr <- err
				return
			}
			// Send a ping before echoing the last message.
			if i == 2 {
				if err := writeUnmaskedFrame(conn, true, 0x9, []byte("hb")); err != nil {
					serverErr <- err
					return
				}
				pongPayload, err := readServerMaskedFrame(br)
				if err != nil {
					serverErr <- err
					return
				}
				if string(pongPayload) != "hb" {
					serverErr <- io.ErrUnexpectedEOF
					return
				}
				// Echo as fragmented 2-part message.
				half := len(payload) / 2
				if err := writeUnmaskedFrame(conn, false, 0x1, payload[:half]); err != nil {
					serverErr <- err
					return
				}
				if err := writeUnmaskedFrame(conn, true, 0x0, payload[half:]); err != nil {
					serverErr <- err
					return
				}
			} else {
				if err := writeUnmaskedFrame(conn, true, 0x1, payload); err != nil {
					serverErr <- err
					return
				}
			}
		}

		serverErr <- nil
	}()

	ws, err := dialWS("ws://"+ln.Addr().String()+"/devtools/browser/test", 2*time.Second)
	if err != nil {
		t.Fatalf("dialWS: %v", err)
	}
	defer ws.Close()

	cases := [][]byte{
		[]byte(`{"id":1}`),
		bytes.Repeat([]byte("A"), 512),
		bytes.Repeat([]byte("B"), 70000),
	}

	for _, want := range cases {
		if err := ws.WriteText(want); err != nil {
			t.Fatalf("WriteText(%d): %v", len(want), err)
		}
		got, err := ws.ReadMessage()
		if err != nil {
			t.Fatalf("ReadMessage(%d): %v", len(want), err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("echo mismatch for len=%d: got len=%d", len(want), len(got))
		}
	}

	if err := <-serverErr; err != nil {
		t.Fatalf("mock server error: %v", err)
	}
}

func readServerMaskedFrame(br *bufio.Reader) ([]byte, error) {
	var hdr [2]byte
	if _, err := io.ReadFull(br, hdr[:]); err != nil {
		return nil, err
	}
	if hdr[1]&0x80 == 0 {
		return nil, io.ErrUnexpectedEOF
	}
	length := uint64(hdr[1] & 0x7F)
	switch length {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return nil, err
		}
		length = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(br, ext[:]); err != nil {
			return nil, err
		}
		length = binary.BigEndian.Uint64(ext[:])
	}
	var mask [4]byte
	if _, err := io.ReadFull(br, mask[:]); err != nil {
		return nil, err
	}
	payload := make([]byte, length)
	if _, err := io.ReadFull(br, payload); err != nil {
		return nil, err
	}
	for i := range payload {
		payload[i] ^= mask[i%4]
	}
	return payload, nil
}

func writeUnmaskedFrame(w io.Writer, fin bool, opcode byte, payload []byte) error {
	var hdr [10]byte
	if fin {
		hdr[0] = 0x80 | opcode
	} else {
		hdr[0] = opcode
	}
	idx := 2
	n := len(payload)
	switch {
	case n <= 125:
		hdr[1] = byte(n)
	case n <= 65535:
		hdr[1] = 126
		binary.BigEndian.PutUint16(hdr[2:4], uint16(n))
		idx = 4
	default:
		hdr[1] = 127
		binary.BigEndian.PutUint64(hdr[2:10], uint64(n))
		idx = 10
	}
	if _, err := w.Write(hdr[:idx]); err != nil {
		return err
	}
	_, err := w.Write(payload)
	return err
}

func TestComputeAcceptKey(t *testing.T) {
	got := computeAcceptKey("dGhlIHNhbXBsZSBub25jZQ==")
	want := "s3pPLMBiTxaQ9kYGzzhZRbK+xOo="
	if !strings.EqualFold(got, want) && got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

