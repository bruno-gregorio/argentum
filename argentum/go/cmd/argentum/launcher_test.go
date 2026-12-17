package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/config"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
)

func TestParseFlagsPreservesChromeOrderAndStripsArgentum(t *testing.T) {
	in := []string{
		"--headless=new",
		"--argentum-os=windows",
		"--remote-debugging-port=0",
		"--proxy-server=http://127.0.0.1:8080",
		"--argentum-seed", "42",
		"--argentum-profile",
		"--argentum-geoip",
		"--argentum-geoip-db=/tmp/db.mmdb",
		"https://example.com",
	}

	opts, chromeArgs, err := ParseFlags(in)
	if err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}

	wantChrome := []string{
		"--headless=new",
		"--remote-debugging-port=0",
		"--proxy-server=http://127.0.0.1:8080",
		"https://example.com",
	}
	if !reflect.DeepEqual(chromeArgs, wantChrome) {
		t.Fatalf("chromeArgs = %v, want %v", chromeArgs, wantChrome)
	}
	if !opts.EnableProfile || !opts.EnableGeoIP || !opts.HasOS || opts.OS != "windows" || !opts.HasSeed || opts.Seed != 42 {
		t.Fatalf("unexpected opts: %+v", opts)
	}
	if opts.Proxy != "http://127.0.0.1:8080" || opts.GeoIPDB != "/tmp/db.mmdb" {
		t.Fatalf("unexpected proxy/db: %+v", opts)
	}
}

func TestPrepareLaunchPassthroughAndUnsetModes(t *testing.T) {
	baseDir := t.TempDir()
	var exePath, wantBin string
	switch runtime.GOOS {
	case "linux":
		exePath = filepath.Join(baseDir, "usr", "bin", "argentum")
		wantBin = filepath.Join(baseDir, "usr", "lib", "argentum", "chrome")
	case "darwin":
		macDir := filepath.Join(baseDir, "Argentum.app", "Contents", "MacOS")
		exePath = filepath.Join(macDir, "Argentum")
		wantBin = filepath.Join(macDir, "ArgentumBrowser")
	case "windows":
		exePath = filepath.Join(baseDir, "argentum.exe")
		wantBin = filepath.Join(baseDir, "chrome.exe")
	default:
		exePath = filepath.Join(baseDir, "argentum")
		wantBin = "chrome"
	}

	// Unset ARGENTUM_CONFIG stays unset when no --argentum-* flags are passed.
	spec1, err := PrepareLaunch(context.Background(), exePath, []string{"--headless=new"}, []string{"PATH=/usr/bin"}, nil)
	if err != nil {
		t.Fatalf("PrepareLaunch unset: %v", err)
	}
	if spec1.ChromeBin != wantBin {
		t.Fatalf("ChromeBin = %q, want %q", spec1.ChromeBin, wantBin)
	}
	if _, ok := envToMap(spec1.Env)["ARGENTUM_CONFIG"]; ok {
		t.Fatal("expected ARGENTUM_CONFIG to remain unset")
	}
	env1 := envToMap(spec1.Env)
	if runtime.GOOS == "linux" {
		if !strings.HasPrefix(env1["LD_LIBRARY_PATH"], filepath.Join(baseDir, "usr", "lib", "argentum")) {
			t.Fatalf("unexpected LD_LIBRARY_PATH: %q", env1["LD_LIBRARY_PATH"])
		}
	}
	if runtime.GOOS != "windows" && env1["CHROME_WRAPPER"] != exePath {
		t.Fatalf("unexpected CHROME_WRAPPER: %q", env1["CHROME_WRAPPER"])
	}

	// Pre-set ARGENTUM_CONFIG is preserved verbatim without modification.
	customJSON := `{"seed":99}`
	spec2, err := PrepareLaunch(context.Background(), exePath, []string{"--headless=new"}, []string{"ARGENTUM_CONFIG=" + customJSON}, nil)
	if err != nil {
		t.Fatalf("PrepareLaunch passthrough: %v", err)
	}
	if got := envToMap(spec2.Env)["ARGENTUM_CONFIG"]; got != customJSON {
		t.Fatalf("ARGENTUM_CONFIG = %q, want %q", got, customJSON)
	}
}

func TestPrepareLaunchProfileAndGeoIP(t *testing.T) {
	mmdbPath := filepath.Join(t.TempDir(), "test.mmdb")
	if err := os.WriteFile(mmdbPath, buildSingleEntryMMDB(t, "198.51.100.42", "DE", "Europe/Berlin", 52.52, 13.405), 0o600); err != nil {
		t.Fatalf("write mmdb: %v", err)
	}

	ipSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, "198.51.100.42")
	}))
	defer ipSrv.Close()

	spec, err := PrepareLaunch(
		context.Background(),
		filepath.Join(t.TempDir(), "argentum"),
		[]string{
			"--argentum-profile",
			"--argentum-os=windows",
			"--argentum-seed=133742",
			"--argentum-geoip",
			"--argentum-geoip-db=" + mmdbPath,
			"--argentum-print-config",
		},
		[]string{"PATH=/usr/bin"},
		[]string{ipSrv.URL},
	)
	if err != nil {
		t.Fatalf("PrepareLaunch profile+geoip: %v", err)
	}
	if !spec.PrintConfig {
		t.Fatal("expected PrintConfig=true")
	}

	var cfg config.MaskConfig
	if err := json.Unmarshal([]byte(spec.ConfigJSON), &cfg); err != nil {
		t.Fatalf("unmarshal ConfigJSON: %v", err)
	}
	if err := profile.Validate(cfg); err != nil {
		t.Fatalf("profile.Validate failed: %v", err)
	}
	if cfg.Timezone != "Europe/Berlin" || cfg.Locale != "de-DE" || cfg.WebRTC.IPv4 != "198.51.100.42" {
		t.Fatalf("unexpected GeoIP overrides: tz=%q locale=%q ip4=%q", cfg.Timezone, cfg.Locale, cfg.WebRTC.IPv4)
	}
}

func TestParseFlagsMCP(t *testing.T) {
	in := []string{
		"--user-data-dir=/tmp/arg-prof",
		"--mcp-port=10800",
		"--mcp-max-ports", "5",
		"--mcp-allow-upload-dir=/tmp/uploads",
		"--mcp-download-dir=/tmp/downloads",
		"--mcp-max-sessions=12",
		"--mcp-max-tabs-per-agent=4",
		"--mcp-max-total-tabs=20",
		"--mcp-dom-on-disk",
		"--headless=new",
	}
	opts, chromeArgs, err := ParseFlags(in)
	if err != nil {
		t.Fatalf("ParseFlags: %v", err)
	}
	wantChrome := []string{"--user-data-dir=/tmp/arg-prof", "--headless=new"}
	if !reflect.DeepEqual(chromeArgs, wantChrome) {
		t.Fatalf("chromeArgs = %v, want %v", chromeArgs, wantChrome)
	}
	if opts.MCPPort != 10800 || opts.MCPMaxPorts != 5 || !opts.HasMCPPort {
		t.Fatalf("unexpected MCP port opts: %+v", opts)
	}
	if opts.UserDataDir != "/tmp/arg-prof" {
		t.Fatalf("unexpected MCP opts: %+v", opts)
	}
	if opts.MCPDownloadDir != "/tmp/downloads" || opts.MCPMaxSessions != 12 || opts.MCPMaxTabsAgent != 4 || opts.MCPMaxTotalTabs != 20 || !opts.MCPDOMOnDisk {
		t.Fatalf("unexpected MCP quota/dir opts: %+v", opts)
	}

	// Default port=10787 and maxPorts=9 when omitted.
	defOpts, _, err := ParseFlags([]string{"--headless=new"})
	if err != nil {
		t.Fatalf("ParseFlags defaults: %v", err)
	}
	if defOpts.MCPPort != 10787 || defOpts.MCPMaxPorts != 9 || defOpts.DisableMCP || defOpts.NewInstance {
		t.Fatalf("unexpected MCP defaults: %+v", defOpts)
	}

	newInstOpts, newInstChrome, err := ParseFlags([]string{"--new-instance", "--headless=new"})
	if err != nil {
		t.Fatalf("ParseFlags --new-instance: %v", err)
	}
	if !newInstOpts.NewInstance || !reflect.DeepEqual(newInstChrome, []string{"--headless=new"}) {
		t.Fatalf("unexpected --new-instance parse: opts=%+v chrome=%v", newInstOpts, newInstChrome)
	}

	stripped := StripStdioProxyFlags([]string{
		"--mcp-stdio",
		"--mcp-agent-id=a1",
		"--mcp-session-key", "s1",
		"--mcp-port=10811",
		"--headless=new",
	})
	wantStripped := []string{"--mcp-port=10811", "--headless=new"}
	if !reflect.DeepEqual(stripped, wantStripped) {
		t.Fatalf("StripStdioProxyFlags = %v, want %v", stripped, wantStripped)
	}
}

func buildSingleEntryMMDB(t *testing.T, ipStr, country, tz string, lat, lon float64) []byte {
	t.Helper()
	ip4 := net.ParseIP(ipStr).To4()
	if ip4 == nil {
		t.Fatalf("bad ipv4 %q", ipStr)
	}

	var dataSec bytes.Buffer
	writeStr := func(s string) {
		dataSec.WriteByte(byte((2 << 5) | len(s)))
		dataSec.WriteString(s)
	}
	// Map of 2 entries: "country" -> {"iso_code": country}, "location" -> {"time_zone": tz}
	dataSec.WriteByte(byte((7 << 5) | 2))
	writeStr("country")
	dataSec.WriteByte(byte((7 << 5) | 1))
	writeStr("iso_code")
	writeStr(country)
	writeStr("location")
	dataSec.WriteByte(byte((7 << 5) | 1))
	writeStr("time_zone")
	writeStr(tz)
	_ = lat
	_ = lon

	// 128-bit trie containing just the 96 zero bits + 24 bits (/24 prefix) -> 120 nodes.
	totalBits := 96 + 24
	nodeCount := uint32(totalBits)
	nodes := make([][2]uint32, nodeCount)
	for i := range nodes {
		nodes[i] = [2]uint32{nodeCount, nodeCount}
	}
	for i := 0; i < totalBits; i++ {
		var bit uint8
		if i >= 96 {
			bIdx := (i - 96) >> 3
			bit = (ip4[bIdx] >> (7 - uint((i-96)&7))) & 1
		}
		if i == totalBits-1 {
			nodes[i][bit] = nodeCount + 16 // data offset 0
		} else {
			nodes[i][bit] = uint32(i + 1)
		}
	}

	var out bytes.Buffer
	for _, n := range nodes {
		var b [8]byte
		binary.BigEndian.PutUint32(b[0:4], n[0])
		binary.BigEndian.PutUint32(b[4:8], n[1])
		out.Write(b[:])
	}
	out.Write(make([]byte, 16))
	out.Write(dataSec.Bytes())
	out.WriteString("\xab\xcd\xefMaxMind.com")

	// Metadata map with 4 entries: binary_format_major_version=2, node_count, record_size=32, ip_version=6
	writeMetaStr := func(s string) {
		out.WriteByte(byte((2 << 5) | len(s)))
		out.WriteString(s)
	}
	writeMetaUint := func(val uint32) {
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], val)
		out.WriteByte(byte((6 << 5) | 4))
		out.Write(b[:])
	}
	out.WriteByte(byte((7 << 5) | 4))
	writeMetaStr("binary_format_major_version")
	writeMetaUint(2)
	writeMetaStr("node_count")
	writeMetaUint(nodeCount)
	writeMetaStr("record_size")
	writeMetaUint(32)
	writeMetaStr("ip_version")
	writeMetaUint(6)
	return out.Bytes()
}
