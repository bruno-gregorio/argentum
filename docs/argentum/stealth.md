# Automation Stealth & Fingerprint Masking

Argentum layers C++ engine-level anti-detection hooks (`argentum/patches/stealth/`) and a Go runtime/TDD harness (`argentum/go/`) onto Chromium without altering upstream `patches/`.

## `ARGENTUM_CONFIG` Contract

Runtime identity overrides are passed as JSON via `ARGENTUM_CONFIG` (inline JSON or file path), avoiding command-line leaks and JavaScript prototype wrappers.

```json
{
  "seed": 133742,
  "navigator": {
    "userAgent": "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36",
    "platform": "Win32",
    "language": "en-US",
    "languages": ["en-US", "en"],
    "hardwareConcurrency": 8,
    "deviceMemory": 8,
    "maxTouchPoints": 0
  },
  "clientHints": {
    "brands": [
      {"brand": "Chromium", "version": "159"},
      {"brand": "Google Chrome", "version": "159"},
      {"brand": "Not_A Brand", "version": "24"}
    ],
    "fullVersion": "159.0.8154.58",
    "platform": "Windows",
    "platformVersion": "15.0.0",
    "architecture": "x86",
    "bitness": "64",
    "model": "",
    "mobile": false
  },
  "screen": {
    "width": 1920,
    "height": 1080,
    "availWidth": 1920,
    "availHeight": 1040,
    "colorDepth": 24,
    "devicePixelRatio": 1.0
  },
  "webgl": {
    "vendor": "Google Inc. (NVIDIA)",
    "renderer": "ANGLE (NVIDIA, NVIDIA GeForce RTX 3060 Direct3D11 vs_5_0 ps_5_0, D3D11)",
    "maxTextureSize": 16384,
    "maxVertexAttribs": 16
  },
  "webgpu": {
    "vendor": "nvidia",
    "architecture": "ampere",
    "description": "NVIDIA GeForce RTX 3060"
  },
  "audio": {
    "sampleRate": 44100,
    "outputLatency": 0.01,
    "maxChannelCount": 2,
    "seed": 133742
  },
  "canvas": {
    "seed": 133742
  },
  "fonts": {
    "os": "windows",
    "allowlist": ["Arial", "Calibri", "Consolas", "Segoe UI", "Times New Roman"]
  },
  "mediaDevices": [
    {"kind": "audioinput", "label": "Microphone (Realtek(R) Audio)", "deviceId": "default", "groupId": "audio-1"},
    {"kind": "audiooutput", "label": "Speakers (Realtek(R) Audio)", "deviceId": "default", "groupId": "audio-1"},
    {"kind": "videoinput", "label": "Integrated Webcam (04f2:b6d0)", "deviceId": "cam-1", "groupId": "video-1"}
  ],
  "voices": [
    {"name": "Microsoft David - English (United States)", "lang": "en-US", "localService": true, "default": true}
  ],
  "timezone": "America/New_York",
  "locale": "en-US",
  "geolocation": {
    "latitude": 40.7128,
    "longitude": -74.006,
    "accuracy": 25.0
  },
  "webrtc": {
    "ipv4": "198.51.100.42",
    "ipv6": "2001:db8:85a3::8a2e:370:7334"
  }
}
```

## Go Launcher & AppImage Runtime

`package_appimage.py` compiles [cmd/argentum](../../argentum/go/cmd/argentum/) with `CGO_ENABLED=0` and bundles it as `usr/bin/argentum` (no Python runtime is shipped). The launcher strips `--argentum-*` flags, optionally builds `ARGENTUM_CONFIG`, sets `LD_LIBRARY_PATH` and `CHROME_WRAPPER`, and starts `usr/lib/argentum/chrome`. It keeps running next to the browser as the [MCP server](mcp.md); with `--disable-mcp`, the browser replaces it through `syscall.Exec`.

- **Profile generation** — `--argentum-profile`, `--argentum-os=<windows|macos|linux>`, and `--argentum-seed=<n>` synthesize a coherent hardware/software preset without setting `ARGENTUM_CONFIG` manually; omit these flags to pass through any existing `ARGENTUM_CONFIG` untouched.
- **External config & inspection** — `--argentum-fingerprint-config=<path|json>` loads a base config (not to be confused with a [project config](configs.md)), and `--argentum-print-config` writes the resolved JSON to stdout without launching Chromium.
- **Proxy-aware GeoIP** — `--argentum-geoip` with `--argentum-geoip-db=<path>` (or `ARGENTUM_GEOIP_DB` / `usr/share/argentum/GeoLite2-City.mmdb`) probes the exit IP via HTTP or SOCKS5 (`--argentum-proxy` or Chromium's `--proxy-server`), applying timezone, locale, coordinates, and `webrtc.ipv4`/`ipv6`.

  ```sh
  ./Argentum-*-x86_64.AppImage \
    --argentum-profile --argentum-os=windows --argentum-seed=133742 \
    --proxy-server=socks5://user:pass@127.0.0.1:1080 \
    --argentum-geoip --argentum-geoip-db=/path/to/GeoLite2-City.mmdb
  ```

## Browser Extensions

[Extensions](configs.md#extensions) can give a browser away: pages can see what an extension changes in them, such as added elements or blocked requests, and can load any file that its `web_accessible_resources` offers to them. `ARGENTUM_CONFIG` does not hide this. Turn off extensions that a project does not need.

## TDD Mock Detection Workflow

1. **Start the mock detection dev server** (interactive HTML UI + machine-readable `window.__DETECTION_RESULT__`):

   ```sh
   cd argentum/go && go run ./cmd/detect-server
   ```

2. **Run Go unit tests** (config schema, profile generator, MMDB/SOCKS5 GeoIP, launcher, WebSocket/CDP framing, server routes):

   ```sh
   cd argentum/go && go test -v ./internal/... ./cmd/...
   ```

3. **Run E2E stealth tests** against `build/src/out/Default/chrome` and the packaged AppImage (`TestStealth_AppImageSmoke`, overridable via `ARGENTUM_BIN` / `ARGENTUM_APPIMAGE`):

   ```sh
   cd argentum/go && go test -v -timeout 360s ./...
   ```

## Related

- [Architecture & Layering](architecture.md) — Ownership boundaries for `argentum/` and upstream paths.
- [Upstream Sync & Rebasing](rebasing.md) — Branch stacking order and squash workflow.

