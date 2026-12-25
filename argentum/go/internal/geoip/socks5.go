package geoip

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"strconv"
	"time"
)

// DialSOCKS5Context establishes a TCP connection to addr through a SOCKS5 proxy (RFC 1928/1929).
func DialSOCKS5Context(ctx context.Context, proxyURL *url.URL, network, addr string) (net.Conn, error) {
	if proxyURL == nil || proxyURL.Host == "" {
		return nil, errors.New("socks5 proxy URL missing host")
	}
	switch network {
	case "tcp", "tcp4", "tcp6":
	default:
		return nil, fmt.Errorf("socks5 unsupported network %q", network)
	}

	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("split target address %q: %w", addr, err)
	}
	port, err := strconv.Atoi(portStr)
	if err != nil || port < 1 || port > 65535 {
		return nil, fmt.Errorf("invalid target port %q", portStr)
	}

	dialer := &net.Dialer{}
	conn, err := dialer.DialContext(ctx, "tcp", proxyURL.Host)
	if err != nil {
		return nil, fmt.Errorf("dial socks5 proxy %s: %w", proxyURL.Host, err)
	}

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	} else {
		_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	}

	if err := socks5Handshake(conn, proxyURL, host, uint16(port)); err != nil {
		_ = conn.Close()
		return nil, err
	}

	_ = conn.SetDeadline(time.Time{})
	return conn, nil
}

func socks5Handshake(conn net.Conn, proxyURL *url.URL, host string, port uint16) error {
	methods := []byte{0x00}
	var user, pass string
	if proxyURL.User != nil {
		user = proxyURL.User.Username()
		pass, _ = proxyURL.User.Password()
		methods = []byte{0x00, 0x02}
	}

	greeting := make([]byte, 2+len(methods))
	greeting[0] = 0x05
	greeting[1] = byte(len(methods))
	copy(greeting[2:], methods)
	if _, err := conn.Write(greeting); err != nil {
		return fmt.Errorf("socks5 write greeting: %w", err)
	}

	var methodReply [2]byte
	if _, err := io.ReadFull(conn, methodReply[:]); err != nil {
		return fmt.Errorf("socks5 read method selection: %w", err)
	}
	if methodReply[0] != 0x05 {
		return fmt.Errorf("socks5 unexpected version %d", methodReply[0])
	}

	switch methodReply[1] {
	case 0x00:
		// No authentication required.
	case 0x02:
		if proxyURL.User == nil {
			return errors.New("socks5 server requested username/password auth without credentials")
		}
		if len(user) > 255 || len(pass) > 255 {
			return errors.New("socks5 credentials exceed 255 bytes")
		}
		authReq := make([]byte, 0, 3+len(user)+len(pass))
		authReq = append(authReq, 0x01, byte(len(user)))
		authReq = append(authReq, user...)
		authReq = append(authReq, byte(len(pass)))
		authReq = append(authReq, pass...)
		if _, err := conn.Write(authReq); err != nil {
			return fmt.Errorf("socks5 write user/pass: %w", err)
		}
		var authReply [2]byte
		if _, err := io.ReadFull(conn, authReply[:]); err != nil {
			return fmt.Errorf("socks5 read user/pass reply: %w", err)
		}
		if authReply[1] != 0x00 {
			return fmt.Errorf("socks5 authentication rejected (status=%d)", authReply[1])
		}
	case 0xff:
		return errors.New("socks5 proxy rejected all offered auth methods")
	default:
		return fmt.Errorf("socks5 unsupported auth method %d", methodReply[1])
	}

	req := make([]byte, 0, 4+len(host)+3)
	req = append(req, 0x05, 0x01, 0x00) // VER=5, CMD=CONNECT, RSV=0
	if ip := net.ParseIP(host); ip != nil {
		if ip4 := ip.To4(); ip4 != nil {
			req = append(req, 0x01)
			req = append(req, ip4...)
		} else {
			req = append(req, 0x04)
			req = append(req, ip.To16()...)
		}
	} else {
		if len(host) > 255 {
			return errors.New("socks5 target hostname exceeds 255 bytes")
		}
		req = append(req, 0x03, byte(len(host)))
		req = append(req, host...)
	}
	var portBuf [2]byte
	binary.BigEndian.PutUint16(portBuf[:], port)
	req = append(req, portBuf[:]...)

	if _, err := conn.Write(req); err != nil {
		return fmt.Errorf("socks5 write connect: %w", err)
	}

	var hdr [4]byte
	if _, err := io.ReadFull(conn, hdr[:]); err != nil {
		return fmt.Errorf("socks5 read connect reply: %w", err)
	}
	if hdr[0] != 0x05 {
		return fmt.Errorf("socks5 unexpected connect reply version %d", hdr[0])
	}
	if hdr[1] != 0x00 {
		return fmt.Errorf("socks5 connect failed (rep=%d)", hdr[1])
	}

	var discardLen int
	switch hdr[3] {
	case 0x01:
		discardLen = 4 + 2
	case 0x04:
		discardLen = 16 + 2
	case 0x03:
		var domLen [1]byte
		if _, err := io.ReadFull(conn, domLen[:]); err != nil {
			return fmt.Errorf("socks5 read bound domain length: %w", err)
		}
		discardLen = int(domLen[0]) + 2
	default:
		return fmt.Errorf("socks5 unknown bound atyp %d", hdr[3])
	}

	discard := make([]byte, discardLen)
	if _, err := io.ReadFull(conn, discard); err != nil {
		return fmt.Errorf("socks5 read bound address: %w", err)
	}
	return nil
}

