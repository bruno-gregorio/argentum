//go:build linux

package main

import (
	"encoding/binary"
	"io"
	"net"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// fakeWayland serves one registry listing with the given globals.
func fakeWayland(t *testing.T, globals ...string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "wl")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = io.ReadFull(conn, make([]byte, 24))
		order := binary.NativeEndian
		message := func(object uint32, body []byte) {
			out := order.AppendUint32(nil, object)
			out = order.AppendUint32(out, uint32(8+len(body))<<16)
			_, _ = conn.Write(append(out, body...))
		}
		for i, name := range globals {
			body := order.AppendUint32(nil, uint32(i+1))
			body = order.AppendUint32(body, uint32(len(name)+1))
			body = append(body, pad4([]byte(name+"\x00"))...)
			message(2, order.AppendUint32(body, 1))
		}
		message(3, make([]byte, 4))
	}()
	return path
}

// fakeX11 serves one connection setup on a TCP display and returns its name.
func fakeX11(t *testing.T, width, height uint16) string {
	t.Helper()
	for port := 6090; port < 6190; port++ {
		ln, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = ln.Close() })
		go func() {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			defer conn.Close()
			_, _ = io.ReadFull(conn, make([]byte, 12))
			order := binary.LittleEndian
			body := make([]byte, 32+4+8+40)
			order.PutUint16(body[16:], 3) // Vendor length, padded to 4.
			body[20], body[21] = 1, 1     // Screens, formats.
			order.PutUint16(body[44+20:], width)
			order.PutUint16(body[44+22:], height)
			header := []byte{1, 0, 11, 0, 0, 0, 0, 0}
			order.PutUint16(header[6:], uint16(len(body)/4))
			_, _ = conn.Write(append(header, body...))
		}()
		return "127.0.0.1:" + strconv.Itoa(port-6000)
	}
	t.Fatal("no free X11 port")
	return ""
}

func TestHeadlessFallback(t *testing.T) {
	fallback := []string{"--headless=new", "--user-data-dir=/default", "https://example.com"}
	plain := []string{"https://example.com"}
	noMonitor := func(t *testing.T) []string {
		return []string{"WAYLAND_DISPLAY=" + fakeWayland(t, "wl_compositor")}
	}

	tests := []struct {
		name string
		args []string
		env  func(t *testing.T) []string
		want []string
	}{
		{"no display server", plain, func(*testing.T) []string { return nil }, fallback},
		{"empty variables", plain, func(*testing.T) []string { return []string{"DISPLAY=", "WAYLAND_DISPLAY="} }, fallback},
		{"dead Wayland socket", plain, func(*testing.T) []string { return []string{"WAYLAND_DISPLAY=/nonexistent/wl"} }, fallback},
		{"Wayland without monitor", plain, noMonitor, fallback},
		{"Wayland with monitor", plain, func(t *testing.T) []string {
			return []string{"WAYLAND_DISPLAY=" + fakeWayland(t, "wl_compositor", "wl_output")}
		}, plain},
		{"inherited Wayland connection", plain, func(*testing.T) []string { return []string{"WAYLAND_SOCKET=5"} }, plain},
		{"X11 without monitor", plain, func(t *testing.T) []string { return []string{"DISPLAY=" + fakeX11(t, 0, 0)} }, fallback},
		{"X11 with monitor", plain, func(t *testing.T) []string { return []string{"DISPLAY=" + fakeX11(t, 1920, 1080)} }, plain},
		{"session type breaks ties", plain, func(t *testing.T) []string {
			return append(noMonitor(t), "DISPLAY="+fakeX11(t, 1920, 1080), "XDG_SESSION_TYPE=x11")
		}, plain},
		{"explicit platform", []string{"--ozone-platform=x11"}, noMonitor, []string{"--ozone-platform=x11"}},
		{"explicit headless", []string{"--headless"}, noMonitor, []string{"--headless"}},
		{"version query", []string{"--version"}, noMonitor, []string{"--version"}},
		{"explicit profile", []string{"--user-data-dir=/mine"}, noMonitor, []string{"--headless=new", "--user-data-dir=/mine"}},
		{"profile from environment", plain, func(*testing.T) []string { return []string{"CHROME_USER_DATA_DIR=/env"} },
			[]string{"--headless=new", "--user-data-dir=/env", "https://example.com"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var log strings.Builder
			got := withHeadlessFallback(tt.args, tt.env(t), "/default", &log)
			if !reflect.DeepEqual(got, tt.want) {
				t.Fatalf("args = %v, want %v", got, tt.want)
			}
			if fellBack := len(got) > len(tt.args); fellBack != (log.Len() > 0) {
				t.Fatalf("fell back = %v but log = %q", fellBack, log.String())
			}
		})
	}
}

func TestHeadlessScreen(t *testing.T) {
	for _, tt := range []struct{ args, want []string }{
		{[]string{"--headless=new"}, []string{"--screen-info={1920x1080}", "--headless=new"}},
		{[]string{"--headless", "--screen-info={800x600}"}, []string{"--headless", "--screen-info={800x600}"}},
		{[]string{"about:blank"}, []string{"about:blank"}},
	} {
		if got := withHeadlessScreen(tt.args); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("withHeadlessScreen(%v) = %v, want %v", tt.args, got, tt.want)
		}
	}
}
