package geoip

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"os"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
)

// Test-only MMDB v2.0 encoder for deterministic unit tests across 24/28/32-bit record sizes.
type mmdbBuilder struct {
	ipVersion  uint16
	recordSize uint16
	nodes      [][2]uint32
	dataSec    bytes.Buffer
}

func newMMDBBuilder(ipVersion, recordSize uint16) *mmdbBuilder {
	return &mmdbBuilder{
		ipVersion:  ipVersion,
		recordSize: recordSize,
		nodes:      [][2]uint32{{0, 0}},
	}
}

func (b *mmdbBuilder) insert(ipNet net.IP, prefixBits int, payload map[string]any) uint32 {
	dataOffset := uint32(b.dataSec.Len())
	encodeMMDBValue(&b.dataSec, payload)

	var addrBytes []byte
	var zeroPrefix int
	if b.ipVersion == 4 {
		addrBytes = ipNet.To4()
	} else if ip4 := ipNet.To4(); ip4 != nil {
		addrBytes = ip4
		zeroPrefix = 96
	} else {
		addrBytes = ipNet.To16()
	}

	node := uint32(0)
	stepBit := func(bit uint8, isLast bool) {
		if isLast {
			return
		}
		next := b.nodes[node][bit]
		if next == 0 {
			next = uint32(len(b.nodes))
			b.nodes = append(b.nodes, [2]uint32{0, 0})
			b.nodes[node][bit] = next
		}
		node = next
	}

	totalSteps := zeroPrefix + prefixBits
	stepIdx := 0
	for i := 0; i < zeroPrefix; i++ {
		stepIdx++
		stepBit(0, stepIdx == totalSteps)
	}
	for i := 0; i < prefixBits; i++ {
		byteIdx := i >> 3
		bit := (addrBytes[byteIdx] >> (7 - uint(i&7))) & 1
		stepIdx++
		if stepIdx == totalSteps {
			// Remember last bit on node so caller encodes pointer after nodeCount is finalized.
			_ = bit
			return (node << 1) | uint32(bit)
		}
		stepBit(bit, false)
	}
	_ = dataOffset
	return 0
}

type mmdbEntry struct {
	ip         string
	prefixBits int
	payload    map[string]any
}

func buildTestMMDB(t *testing.T, ipVersion, recordSize uint16, entries []mmdbEntry) []byte {
	t.Helper()
	b := newMMDBBuilder(ipVersion, recordSize)

	type pendingLeaf struct {
		node   uint32
		bit    uint8
		offset uint32
	}
	var leaves []pendingLeaf

	for _, e := range entries {
		ip := net.ParseIP(e.ip)
		if ip == nil {
			t.Fatalf("bad IP %q", e.ip)
		}
		dataOffset := uint32(b.dataSec.Len())
		encodeMMDBValue(&b.dataSec, e.payload)

		var addrBytes []byte
		var zeroPrefix int
		if ipVersion == 4 {
			addrBytes = ip.To4()
		} else if ip4 := ip.To4(); ip4 != nil {
			addrBytes = ip4
			zeroPrefix = 96
		} else {
			addrBytes = ip.To16()
		}

		bits := make([]uint8, 0, zeroPrefix+e.prefixBits)
		for i := 0; i < zeroPrefix; i++ {
			bits = append(bits, 0)
		}
		for i := 0; i < e.prefixBits; i++ {
			bits = append(bits, (addrBytes[i>>3]>>(7-uint(i&7)))&1)
		}

		node := uint32(0)
		for i, bit := range bits {
			if i == len(bits)-1 {
				leaves = append(leaves, pendingLeaf{node: node, bit: bit, offset: dataOffset})
				break
			}
			next := b.nodes[node][bit]
			if next == 0 {
				next = uint32(len(b.nodes))
				b.nodes = append(b.nodes, [2]uint32{0, 0})
				b.nodes[node][bit] = next
			}
			node = next
		}
	}

	nodeCount := uint32(len(b.nodes))
	for i := range b.nodes {
		for bit := 0; bit < 2; bit++ {
			if b.nodes[i][bit] == 0 {
				b.nodes[i][bit] = nodeCount // not found marker
			}
		}
	}
	for _, lf := range leaves {
		b.nodes[lf.node][lf.bit] = nodeCount + 16 + lf.offset
	}

	var out bytes.Buffer
	nodeBytes := make([]byte, (recordSize*2)/8)
	for _, n := range b.nodes {
		switch recordSize {
		case 24:
			nodeBytes[0] = byte(n[0] >> 16)
			nodeBytes[1] = byte(n[0] >> 8)
			nodeBytes[2] = byte(n[0])
			nodeBytes[3] = byte(n[1] >> 16)
			nodeBytes[4] = byte(n[1] >> 8)
			nodeBytes[5] = byte(n[1])
		case 28:
			nodeBytes[0] = byte(n[0] >> 16)
			nodeBytes[1] = byte(n[0] >> 8)
			nodeBytes[2] = byte(n[0])
			nodeBytes[3] = byte(((n[0] >> 24) << 4) | ((n[1] >> 24) & 0x0f))
			nodeBytes[4] = byte(n[1] >> 16)
			nodeBytes[5] = byte(n[1] >> 8)
			nodeBytes[6] = byte(n[1])
		case 32:
			binary.BigEndian.PutUint32(nodeBytes[0:4], n[0])
			binary.BigEndian.PutUint32(nodeBytes[4:8], n[1])
		}
		out.Write(nodeBytes)
	}
	// 16 zero bytes separator between search tree and data section.
	out.Write(make([]byte, 16))
	out.Write(b.dataSec.Bytes())
	out.Write(metadataMarker)
	encodeMMDBValue(&out, map[string]any{
		"binary_format_major_version": uint16(2),
		"binary_format_minor_version": uint16(0),
		"node_count":                  uint32(nodeCount),
		"record_size":                 uint16(recordSize),
		"ip_version":                  uint16(ipVersion),
		"database_type":               "Argentum-Test-City",
	})
	return out.Bytes()
}

func encodeMMDBValue(buf *bytes.Buffer, v any) {
	switch x := v.(type) {
	case string:
		writeMMDBHeader(buf, mmdbTypeString, len(x))
		buf.WriteString(x)
	case float64:
		writeMMDBHeader(buf, mmdbTypeDouble, 8)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], math.Float64bits(x))
		buf.Write(b[:])
	case uint16:
		var tmp [2]byte
		binary.BigEndian.PutUint16(tmp[:], x)
		trimmed := trimLeadingZeroes(tmp[:])
		writeMMDBHeader(buf, mmdbTypeUint16, len(trimmed))
		buf.Write(trimmed)
	case uint32:
		var tmp [4]byte
		binary.BigEndian.PutUint32(tmp[:], x)
		trimmed := trimLeadingZeroes(tmp[:])
		writeMMDBHeader(buf, mmdbTypeUint32, len(trimmed))
		buf.Write(trimmed)
	case map[string]any:
		writeMMDBHeader(buf, mmdbTypeMap, len(x))
		for k, val := range x {
			encodeMMDBValue(buf, k)
			encodeMMDBValue(buf, val)
		}
	default:
		panic(fmt.Sprintf("unsupported test MMDB type %T", v))
	}
}

func writeMMDBHeader(buf *bytes.Buffer, typeNum, size int) {
	var szByte int
	switch {
	case size < 29:
		szByte = size
	case size < 285:
		szByte = 29
	default:
		szByte = 30
	}
	if typeNum < 8 {
		buf.WriteByte(byte((typeNum << 5) | szByte))
	} else {
		buf.WriteByte(byte(szByte))
		buf.WriteByte(byte(typeNum - 7))
	}
	switch szByte {
	case 29:
		buf.WriteByte(byte(size - 29))
	case 30:
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(size-285))
		buf.Write(b[:])
	}
}

func trimLeadingZeroes(b []byte) []byte {
	i := 0
	for i < len(b) && b[i] == 0 {
		i++
	}
	return b[i:]
}

func TestMMDBLookup24And28Bit(t *testing.T) {
	entries := []mmdbEntry{
		{
			ip:         "198.51.100.0",
			prefixBits: 24,
			payload: map[string]any{
				"country": map[string]any{"iso_code": "US"},
				"location": map[string]any{
					"time_zone":       "America/New_York",
					"latitude":        40.7128,
					"longitude":       -74.006,
					"accuracy_radius": uint16(10),
				},
			},
		},
		{
			ip:         "203.0.113.0",
			prefixBits: 24,
			payload: map[string]any{
				"country": map[string]any{"iso_code": "BR"},
				"location": map[string]any{
					"time_zone":       "America/Sao_Paulo",
					"latitude":        -23.5505,
					"longitude":       -46.6333,
					"accuracy_radius": uint16(20),
				},
			},
		},
		{
			ip:         "2001:db8::",
			prefixBits: 32,
			payload: map[string]any{
				"country": map[string]any{"iso_code": "DE"},
				"location": map[string]any{
					"time_zone":       "Europe/Berlin",
					"latitude":        52.52,
					"longitude":       13.405,
					"accuracy_radius": uint16(5),
				},
			},
		},
	}

	for _, recSize := range []uint16{24, 28} {
		t.Run(fmt.Sprintf("record_%d", recSize), func(t *testing.T) {
			raw := buildTestMMDB(t, 6, recSize, entries)
			path := filepath.Join(t.TempDir(), fmt.Sprintf("test-%d.mmdb", recSize))
			if err := os.WriteFile(path, raw, 0o600); err != nil {
				t.Fatalf("write mmdb: %v", err)
			}
			db, err := Open(path)
			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			r1, err := db.Lookup(net.ParseIP("198.51.100.42"))
			if err != nil || !r1.Found || r1.CountryCode != "US" || r1.Timezone != "America/New_York" || r1.AccuracyRadiusKm != 10 {
				t.Fatalf("unexpected US lookup: %+v err=%v", r1, err)
			}
			r2, err := db.Lookup(net.ParseIP("203.0.113.77"))
			if err != nil || !r2.Found || r2.CountryCode != "BR" || r2.Timezone != "America/Sao_Paulo" {
				t.Fatalf("unexpected BR lookup: %+v err=%v", r2, err)
			}
			r3, err := db.Lookup(net.ParseIP("2001:db8::99"))
			if err != nil || !r3.Found || r3.CountryCode != "DE" || r3.Timezone != "Europe/Berlin" {
				t.Fatalf("unexpected DE IPv6 lookup: %+v err=%v", r3, err)
			}
			miss, err := db.Lookup(net.ParseIP("192.0.2.15"))
			if err != nil || miss.Found {
				t.Fatalf("expected miss for 192.0.2.15, got %+v err=%v", miss, err)
			}
		})
	}
}

func TestDetectExitIPAndApplyThroughHTTPAndSOCKS5(t *testing.T) {
	ipServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "203.0.113.55\n")
	}))
	defer ipServer.Close()

	// Direct IP lookup test
	directIP, err := DetectExitIP(context.Background(), "", []string{ipServer.URL})
	if err != nil || directIP.String() != "203.0.113.55" {
		t.Fatalf("direct DetectExitIP got %v err=%v", directIP, err)
	}

	// HTTP proxy mock returning a different exit IP
	httpProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.RequestURI == "" || r.URL.Host == "" {
			http.Error(w, "not a proxy request", http.StatusBadRequest)
			return
		}
		_, _ = io.WriteString(w, "198.51.100.88")
	}))
	defer httpProxy.Close()

	proxiedIP, err := DetectExitIP(context.Background(), httpProxy.URL, []string{"http://ip-echo.invalid/ip"})
	if err != nil || proxiedIP.String() != "198.51.100.88" {
		t.Fatalf("HTTP proxy DetectExitIP got %v err=%v", proxiedIP, err)
	}

	// Minimal local SOCKS5 proxy supporting both no-auth and user/pass auth
	socksAddr, closeSocks := startMockSOCKS5Proxy(t, "user1", "secret1")
	defer closeSocks()

	socksIP, err := DetectExitIP(context.Background(), "socks5://user1:secret1@"+socksAddr, []string{ipServer.URL})
	if err != nil || socksIP.String() != "203.0.113.55" {
		t.Fatalf("SOCKS5 DetectExitIP got %v err=%v", socksIP, err)
	}

	// Full GeoIP resolve -> MaskConfig apply
	mmdbBytes := buildTestMMDB(t, 6, 24, []mmdbEntry{
		{
			ip:         "203.0.113.0",
			prefixBits: 24,
			payload: map[string]any{
				"country": map[string]any{"iso_code": "BR"},
				"location": map[string]any{
					"time_zone":       "America/Sao_Paulo",
					"latitude":        -23.5505,
					"longitude":       -46.6333,
					"accuracy_radius": uint16(12),
				},
			},
		},
	})
	db, err := FromBytes(mmdbBytes)
	if err != nil {
		t.Fatalf("FromBytes: %v", err)
	}

	res, err := LookupAndResolve(context.Background(), db, "socks5://user1:secret1@"+socksAddr, []string{ipServer.URL})
	if err != nil {
		t.Fatalf("LookupAndResolve: %v", err)
	}

	cfg, err := profile.Generate(profile.Options{OS: "windows", Seed: 42})
	if err != nil {
		t.Fatalf("profile.Generate: %v", err)
	}
	ApplyToConfig(&cfg, res)

	if cfg.Timezone != "America/Sao_Paulo" || cfg.Locale != "pt-BR" || cfg.Navigator.Language != "pt-BR" {
		t.Fatalf("unexpected geoip config localization: tz=%q loc=%q navLang=%q", cfg.Timezone, cfg.Locale, cfg.Navigator.Language)
	}
	if cfg.WebRTC.IPv4 != "203.0.113.55" {
		t.Fatalf("expected WebRTC IPv4 203.0.113.55, got %q", cfg.WebRTC.IPv4)
	}
	if cfg.Geolocation.Accuracy != 12000 {
		t.Fatalf("expected Geolocation accuracy 12000m, got %g", cfg.Geolocation.Accuracy)
	}
}

func startMockSOCKS5Proxy(t *testing.T, wantUser, wantPass string) (string, func()) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen mock socks5: %v", err)
	}
	done := make(chan struct{})
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				select {
				case <-done:
					return
				default:
					return
				}
			}
			go handleMockSOCKS5Conn(c, wantUser, wantPass)
		}
	}()
	return ln.Addr().String(), func() {
		close(done)
		_ = ln.Close()
	}
}

func handleMockSOCKS5Conn(c net.Conn, wantUser, wantPass string) {
	defer func() { _ = c.Close() }()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))

	var hdr [2]byte
	if _, err := io.ReadFull(c, hdr[:]); err != nil {
		return
	}
	methods := make([]byte, hdr[1])
	if _, err := io.ReadFull(c, methods); err != nil {
		return
	}
	hasUserPass := false
	for _, m := range methods {
		if m == 0x02 {
			hasUserPass = true
		}
	}
	if !hasUserPass {
		_, _ = c.Write([]byte{0x05, 0xff})
		return
	}
	_, _ = c.Write([]byte{0x05, 0x02})

	var authHdr [2]byte
	if _, err := io.ReadFull(c, authHdr[:]); err != nil {
		return
	}
	u := make([]byte, authHdr[1])
	if _, err := io.ReadFull(c, u); err != nil {
		return
	}
	var pLen [1]byte
	if _, err := io.ReadFull(c, pLen[:]); err != nil {
		return
	}
	p := make([]byte, pLen[0])
	if _, err := io.ReadFull(c, p); err != nil {
		return
	}
	if string(u) != wantUser || string(p) != wantPass {
		_, _ = c.Write([]byte{0x01, 0x01})
		return
	}
	_, _ = c.Write([]byte{0x01, 0x00})

	var req [4]byte
	if _, err := io.ReadFull(c, req[:]); err != nil || req[1] != 0x01 {
		return
	}
	var host string
	switch req[3] {
	case 0x01:
		var ip [4]byte
		_, _ = io.ReadFull(c, ip[:])
		host = net.IP(ip[:]).String()
	case 0x03:
		var l [1]byte
		_, _ = io.ReadFull(c, l[:])
		d := make([]byte, l[0])
		_, _ = io.ReadFull(c, d)
		host = string(d)
	case 0x04:
		var ip [16]byte
		_, _ = io.ReadFull(c, ip[:])
		host = net.IP(ip[:]).String()
	default:
		return
	}
	var pb [2]byte
	_, _ = io.ReadFull(c, pb[:])
	port := binary.BigEndian.Uint16(pb[:])

	upstream, err := net.DialTimeout("tcp", net.JoinHostPort(host, fmt.Sprintf("%d", port)), 5*time.Second)
	if err != nil {
		_, _ = c.Write([]byte{0x05, 0x05, 0x00, 0x01, 0, 0, 0, 0, 0, 0})
		return
	}
	defer func() { _ = upstream.Close() }()

	_, _ = c.Write([]byte{0x05, 0x00, 0x00, 0x01, 127, 0, 0, 1, 0, 0})
	_ = c.SetDeadline(time.Time{})

	errc := make(chan error, 2)
	go func() { _, e := io.Copy(upstream, c); errc <- e }()
	go func() { _, e := io.Copy(c, upstream); errc <- e }()
	<-errc
}

