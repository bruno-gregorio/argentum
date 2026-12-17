//go:build linux

package main

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const displayProbeTimeout = 2 * time.Second

// missingDisplay explains why the display Chromium would pick is unusable, or
// returns "" when it is usable or the probe is inconclusive. The choice mirrors
// SetOzonePlatformForLinuxIfNeeded in ui/linux/display_server_utils.cc.
func missingDisplay(args []string, env map[string]string) string {
	x11Display := env["DISPLAY"]
	if val, ok := switchValue(args, "display"); ok {
		x11Display = val
	}
	waylandSocket, hasWayland := waylandSocketPath(env)
	useWayland := hasWayland
	if hasWayland && x11Display != "" {
		useWayland = env["XDG_SESSION_TYPE"] == "wayland"
	}

	switch {
	case useWayland && waylandSocket == "":
		return "" // Inherited WAYLAND_SOCKET fd: probing would consume it.
	case useWayland:
		return probeWayland(waylandSocket)
	case x11Display != "":
		return probeX11(x11Display, env)
	default:
		return "no display server found"
	}
}

// waylandSocketPath resolves the socket like wl_display_connect(nullptr). The
// path is empty when the connection is an inherited file descriptor.
func waylandSocketPath(env map[string]string) (path string, ok bool) {
	if fd, set := env["WAYLAND_SOCKET"]; set {
		return "", fd != ""
	}
	name, set := env["WAYLAND_DISPLAY"]
	if set && name == "" {
		return "", false
	}
	if filepath.IsAbs(name) {
		return name, true
	}
	runtimeDir := env["XDG_RUNTIME_DIR"]
	if set {
		return filepath.Join(runtimeDir, name), true
	}
	path = filepath.Join(runtimeDir, "wayland-0")
	if _, err := os.Stat(path); runtimeDir == "" || err != nil {
		return "", false
	}
	return path, true
}

// probeWayland lists the compositor's globals and looks for a wl_output, which
// Chromium waits for without a timeout.
func probeWayland(socket string) string {
	conn, err := net.DialTimeout("unix", socket, displayProbeTimeout)
	if err != nil {
		return fmt.Sprintf("cannot connect to the Wayland display: %v", err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(displayProbeTimeout))

	const (
		displayID, registryID, callbackID = 1, 2, 3
		opSync, opGetRegistry             = 0, 1
		evGlobal, evDone                  = 0, 0
		messageSize                       = 12
	)
	order := binary.NativeEndian
	var req []byte
	for _, word := range []uint32{
		displayID, messageSize<<16 | opGetRegistry, registryID,
		displayID, messageSize<<16 | opSync, callbackID,
	} {
		req = order.AppendUint32(req, word)
	}
	if _, err := conn.Write(req); err != nil {
		return ""
	}

	for {
		var header [8]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return ""
		}
		object, sizeAndOp := order.Uint32(header[:4]), order.Uint32(header[4:])
		size, opcode := int(sizeAndOp>>16), sizeAndOp&0xffff
		if size < len(header) {
			return ""
		}
		body := make([]byte, size-len(header))
		if _, err := io.ReadFull(conn, body); err != nil {
			return ""
		}
		switch {
		case object == registryID && opcode == evGlobal:
			// name(uint32), interface(length-prefixed, NUL-terminated), version.
			if len(body) > 8 && bytes.HasPrefix(body[8:], []byte("wl_output\x00")) {
				return ""
			}
		case object == callbackID && opcode == evDone:
			return "the Wayland session has no monitor"
		case object == displayID:
			return "" // Protocol error.
		}
	}
}

// probeX11 reads the screen size from the X11 connection setup. Xwayland
// reports an empty screen when the session has no monitor.
func probeX11(display string, env map[string]string) string {
	host, rest, ok := strings.Cut(display, ":")
	number, screen, _ := strings.Cut(rest, ".")
	displayNum, err := strconv.Atoi(number)
	if !ok || err != nil || displayNum < 0 {
		return "" // Unusual syntax (socket path, IPv6): leave it to Chromium.
	}
	screenNum, _ := strconv.Atoi(screen)

	conn, err := dialX11(host, displayNum)
	if err != nil {
		return fmt.Sprintf("cannot connect to the X11 display %s: %v", display, err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(displayProbeTimeout))

	authName, authData := x11Cookie(env, number)
	order := binary.LittleEndian
	req := []byte{'l', 0}
	for _, v := range []int{11, 0, len(authName), len(authData), 0} {
		req = order.AppendUint16(req, uint16(v))
	}
	req = append(req, pad4(authName)...)
	req = append(req, pad4(authData)...)
	if _, err := conn.Write(req); err != nil {
		return ""
	}

	var header [8]byte
	if _, err := io.ReadFull(conn, header[:]); err != nil || header[0] != 1 {
		return "" // Refused, e.g. an unsupported auth scheme.
	}
	body := make([]byte, 4*int(order.Uint16(header[6:])))
	if _, err := io.ReadFull(conn, body); err != nil || len(body) < 32 {
		return ""
	}
	width, height, ok := x11ScreenSize(body, screenNum)
	if ok && (width == 0 || height == 0) {
		return fmt.Sprintf("the X11 display %s has no monitor", display)
	}
	return ""
}

func dialX11(host string, displayNum int) (net.Conn, error) {
	if host != "" && host != "unix" {
		return net.DialTimeout("tcp", net.JoinHostPort(host, strconv.Itoa(6000+displayNum)), displayProbeTimeout)
	}
	path := fmt.Sprintf("/tmp/.X11-unix/X%d", displayNum)
	if conn, err := net.DialTimeout("unix", "@"+path, displayProbeTimeout); err == nil {
		return conn, nil
	}
	return net.DialTimeout("unix", path, displayProbeTimeout)
}

// x11ScreenSize walks the setup reply to the requested screen.
func x11ScreenSize(body []byte, screen int) (width, height uint16, ok bool) {
	const (
		fixedSize, formatSize           = 32, 8
		screenSize, depthSize, visualSz = 40, 8, 24
	)
	order := binary.LittleEndian
	vendorLen := int(order.Uint16(body[16:]))
	screens, formats := int(body[20]), int(body[21])
	if screen >= screens {
		return 0, 0, false
	}
	off := fixedSize + (vendorLen+3)&^3 + formats*formatSize
	for i := 0; ; i++ {
		if off+screenSize > len(body) {
			return 0, 0, false
		}
		if i == screen {
			return order.Uint16(body[off+20:]), order.Uint16(body[off+22:]), true
		}
		depths := int(body[off+39])
		off += screenSize
		for ; depths > 0; depths-- {
			if off+depthSize > len(body) {
				return 0, 0, false
			}
			off += depthSize + visualSz*int(order.Uint16(body[off+2:]))
		}
	}
}

// x11Cookie returns the first MIT-MAGIC-COOKIE-1 entry for the display number.
func x11Cookie(env map[string]string, number string) (name, data []byte) {
	const cookieScheme = "MIT-MAGIC-COOKIE-1"
	path := env["XAUTHORITY"]
	if path == "" {
		path = filepath.Join(env["HOME"], ".Xauthority")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, nil
	}
	for len(raw) > 2 {
		raw = raw[2:]        // Address family.
		var fields [4][]byte // Address, display number, scheme, data.
		for i := range fields {
			if len(raw) < 2 {
				return nil, nil
			}
			n := int(binary.BigEndian.Uint16(raw))
			if len(raw) < 2+n {
				return nil, nil
			}
			fields[i], raw = raw[2:2+n], raw[2+n:]
		}
		if (len(fields[1]) == 0 || string(fields[1]) == number) && string(fields[2]) == cookieScheme {
			return fields[2], fields[3]
		}
	}
	return nil, nil
}

func pad4(b []byte) []byte {
	return append(bytes.Clone(b), make([]byte, -len(b)&3)...)
}
