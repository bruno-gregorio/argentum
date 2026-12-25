package e2e

import (
	"context"
	"encoding/json"
	"math"
	"testing"
	"time"
)

// TestMCP_ScreenshotSizeAndScale checks that screenshots keep to max_width and resolution, and that
// scale_x, scale_y, and origin map viewport coordinates onto the image.
func TestMCP_ScreenshotSizeAndScale(t *testing.T) {
	url := servePage(t, `<!doctype html><body style="margin:0;height:3000px">
<div id="b" style="position:absolute;left:50px;top:60px;width:300px;height:200px;background:#c33"></div>`)
	// Each CSS pixel is 2 image pixels.
	inst := launchArgentumWithMCP(t, mcpLaunchConfig{WaitForMCP: true, Headless: true, ExtraArgs: []string{"--force-device-scale-factor=2"}})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	f := openTab(t, ctx, inst, "shots", url)

	type shot struct {
		Out struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		} `json:"output_resolution"`
		ScaleX float64 `json:"scale_x"`
		ScaleY float64 `json:"scale_y"`
		Origin struct {
			X float64 `json:"x"`
			Y float64 `json:"y"`
		} `json:"origin"`
	}
	take := func(args map[string]any) shot {
		t.Helper()
		var s shot
		raw, _ := json.Marshal(f.call("screenshot", args))
		_ = json.Unmarshal(raw, &s)
		return s
	}
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.02 }

	// A limit is filled exactly, not just kept to.
	for _, format := range []string{"webp", "png"} {
		for _, tc := range []struct {
			args         map[string]any
			wantW, wantH float64 // 0 for either
		}{
			{map[string]any{"full_page": true, "max_width": 300}, 300, 0},
			{map[string]any{"full_page": true, "max_height": 800}, 0, 800},
			{map[string]any{"full_page": true, "resolution": "360p"}, 0, 360},
			{map[string]any{"selector": "#b", "max_width": 150}, 150, 100},
			{map[string]any{"clip": map[string]any{"x": 10, "y": 20, "width": 100, "height": 50}, "max_width": 50}, 50, 25},
		} {
			tc.args["format"] = format
			s := take(tc.args)
			if (tc.wantW > 0 && s.Out.Width != tc.wantW) || (tc.wantH > 0 && s.Out.Height != tc.wantH) || s.Out.Width == 0 {
				t.Errorf("%v: %vx%v, want width %v height %v", tc.args, s.Out.Width, s.Out.Height, tc.wantW, tc.wantH)
			}
		}
	}

	for _, tc := range []struct {
		name           string
		args           map[string]any
		originX, origY float64
	}{
		{"selector", map[string]any{"selector": "#b"}, 50, 60},
		{"clip", map[string]any{"clip": map[string]any{"x": 10, "y": 20, "width": 100, "height": 50}}, 10, 20},
		{"full_page", map[string]any{"full_page": true}, 0, 0},
		{"viewport", nil, 0, 0},
	} {
		s := take(tc.args)
		if !near(s.ScaleX, 2) || !near(s.ScaleY, 2) {
			t.Errorf("%s: scale %v x %v for a %vx%v image, want 2 x 2", tc.name, s.ScaleX, s.ScaleY, s.Out.Width, s.Out.Height)
		}
		if !near(s.Origin.X, tc.originX) || !near(s.Origin.Y, tc.origY) {
			t.Errorf("%s: origin %v,%v, want %v,%v", tc.name, s.Origin.X, s.Origin.Y, tc.originX, tc.origY)
		}
	}
}
