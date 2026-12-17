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

	for _, format := range []string{"webp", "png"} {
		if s := take(map[string]any{"format": format, "full_page": true, "max_width": 300}); s.Out.Width > 300 || s.Out.Width == 0 {
			t.Errorf("%s full page with max_width 300: %vx%v", format, s.Out.Width, s.Out.Height)
		}
		if s := take(map[string]any{"format": format, "full_page": true, "resolution": "360p"}); s.Out.Width > 640 || s.Out.Height > 360 || s.Out.Width == 0 {
			t.Errorf("%s full page at 360p: %vx%v", format, s.Out.Width, s.Out.Height)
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
