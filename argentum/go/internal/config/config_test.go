package config

import (
	"encoding/json"
	"testing"
)

func TestDefaultWindowsTestProfileRoundTrip(t *testing.T) {
	p := DefaultWindowsTestProfile(133742)
	raw, err := p.MarshalJSONString()
	if err != nil {
		t.Fatalf("MarshalJSONString failed: %v", err)
	}

	var decoded MaskConfig
	if err := json.Unmarshal([]byte(raw), &decoded); err != nil {
		t.Fatalf("Unmarshal failed: %v", err)
	}

	if decoded.Seed != 133742 || decoded.Canvas.Seed != 133742 || decoded.Audio.Seed != 133742 {
		t.Fatalf("seed mismatch after round-trip: %+v", decoded)
	}
	if decoded.Navigator.Platform != "Win32" || decoded.ClientHints.Platform != "Windows" {
		t.Fatalf("platform mismatch: nav=%q ch=%q", decoded.Navigator.Platform, decoded.ClientHints.Platform)
	}
	if decoded.WebRTC.IPv4 != "198.51.100.42" || decoded.WebRTC.IPv6 != "2001:db8:85a3::8a2e:370:7334" {
		t.Fatalf("unexpected WebRTC config: %+v", decoded.WebRTC)
	}
	if decoded.Audio.SampleRate != 44100 {
		t.Fatalf("expected Audio.SampleRate 44100, got %d", decoded.Audio.SampleRate)
	}
}

