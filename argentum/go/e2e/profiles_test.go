package e2e

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/detectserver"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/geoip"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/profile"
)

// Profiles are generated for every OS, whichever one the browser runs on.
func TestStealth_GeneratedProfiles(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()
	for _, osName := range []string{"windows", "macos", "linux"} {
		t.Run(osName, func(t *testing.T) {
			cfg, err := profile.Generate(profile.Options{OS: osName, Seed: 4242})
			if err != nil {
				t.Fatal(err)
			}
			browser := launchWithConfig(t, &cfg, false)
			q := url.Values{}
			for key, val := range map[string]any{
				"width": cfg.Screen.Width, "height": cfg.Screen.Height,
				"avail_width": cfg.Screen.AvailWidth, "avail_height": cfg.Screen.AvailHeight,
				"color_depth": cfg.Screen.ColorDepth, "dpr": cfg.Screen.DevicePixelRatio,
				"cores": cfg.Navigator.HardwareConcurrency, "memory": cfg.Navigator.DeviceMemory,
				"touch": cfg.Navigator.MaxTouchPoints,
			} {
				q.Set(key, fmt.Sprint(val))
			}
			t.Run("identity", func(t *testing.T) {
				runSuite(t, browser, srv.URL+"/sites/identity?"+identityQueryForProfile(cfg), false)
			})
			t.Run("hardware", func(t *testing.T) {
				runSuite(t, browser, srv.URL+"/sites/hardware?"+q.Encode(), false)
			})
		})
	}
}

// What --argentum-geoip resolves must reach pages as one consistent place.
func TestStealth_GeoIPLocation(t *testing.T) {
	srv := httptest.NewServer(detectserver.NewHandler())
	defer srv.Close()
	for _, tc := range []struct {
		name   string
		res    geoip.Result
		offset string
	}{
		{"Brazil over IPv4", geoip.Result{
			IP: net.ParseIP("203.0.113.7"), CountryCode: "BR", Timezone: "America/Sao_Paulo",
			Latitude: -23.5505, Longitude: -46.6333, AccuracyMeters: 20000,
		}, "180"},
		{"Japan over IPv6", geoip.Result{
			IP: net.ParseIP("2001:db8::7"), CountryCode: "JP", Timezone: "Asia/Tokyo",
			Latitude: 35.6895, Longitude: 139.6917, AccuracyMeters: 10000,
		}, "-540"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := profile.Generate(profile.Options{OS: "windows", Seed: 4242})
			if err != nil {
				t.Fatal(err)
			}
			tc.res.Locale = geoip.LocaleForCountry(tc.res.CountryCode)
			geoip.ApplyToConfig(&cfg, tc.res)
			browser := launchWithConfig(t, &cfg, false)
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			if err := browser.GrantPermissions(ctx, srv.URL, []string{"geolocation"}); err != nil {
				t.Fatal(err)
			}
			q := url.Values{}
			q.Set("timezone", tc.res.Timezone)
			q.Set("expected_offsets", tc.offset)
			q.Set("locale", tc.res.Locale)
			q.Set("lat", fmt.Sprintf("%.4f", tc.res.Latitude))
			q.Set("lon", fmt.Sprintf("%.4f", tc.res.Longitude))
			q.Set("accuracy", fmt.Sprintf("%g", tc.res.AccuracyMeters))
			q.Set("webrtc_ipv4", cfg.WebRTC.IPv4)
			q.Set("webrtc_ipv6", cfg.WebRTC.IPv6)
			runSuite(t, browser, srv.URL+"/sites/network-geo?"+q.Encode(), false)
			runSuite(t, browser, srv.URL+"/sites/identity?"+identityQueryForProfile(cfg), false)
		})
	}
}
