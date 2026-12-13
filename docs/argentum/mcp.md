# Bundled MCP Server

Argentum bundles a pure-Go Model Context Protocol (MCP 2025-03-26) server inside the [Go launcher](../../argentum/go/cmd/argentum/main.go) (`argentum/go/internal/mcp/`) paired with an in-process Chromium C++ `ControlBridge` (`argentum/patches/mcp/`). It launches automatically alongside the browser without opening a Chromium remote debugging TCP port or passing `--remote-debugging-*` flags on the browser command line.

## Architecture & Transport

- **Env-var CDP pipe (`ARGENTUM_CDP_PIPE=1`)**: `ControlBridgeExtraParts` opens Chromium's inherited pipe handler (`FD 3`/`FD 4`) in `PreMainMessageLoopRun`, keeping `--remote-debugging-port` and `--remote-debugging-pipe` off `/proc/<pid>/cmdline`.
- **`ControlBridge` IPC (`ARGENTUM_CONTROL_SOCKET`)**: An internal UI-thread-dispatched Unix domain socket in Chromium (`chrome/browser/argentum/`) providing isolated-world JS execution, per-tab muting and audibility events, native Tab Group sync, Pointer Lock relative mouse deltas (`ForwardMouseEvent`), and on-demand Viz/Audio capture.
- **Discovery & stdio proxy**: Running instances advertise their bound URL and `ControlSocket` via `argentum-mcp.json` inside `--user-data-dir` (or config dir); `--mcp-stdio` bridges external stdio MCP clients to that running HTTP sidecar.

## CLI Flags

Parsed in [`argentum/go/cmd/argentum/launcher.go`](../../argentum/go/cmd/argentum/launcher.go):

- `--mcp-port=<P>` (default `10787`, from silver's atomic mass 107.87; `0` selects an ephemeral port): Preferred loopback port (`127.0.0.1`). If occupied, automatically scans consecutive ports up to `--mcp-max-ports`.
- `--mcp-max-ports=<N>` (default `9`, scanning `P..P+N-1`): Maximum candidate ports tested before giving up cleanly (logging to stderr without terminating the browser).
- `--disable-mcp`: Execs Chromium directly with no MCP sidecar.
- `--mcp-stdio`: Runs a transparent JSON-RPC stdio-to-HTTP proxy targeting an existing Argentum instance; accepts `--mcp-agent-id` and `--mcp-session-key`.
- `--mcp-caps=<groups>`: Comma-separated capability groups (`core`, `input-advanced`, `media`, `network`, `storage`, `devtools`, `stealth`, `all`).
- `--mcp-allow-upload-dir=<dir>`, `--mcp-download-dir=<dir>`: Restricts file chooser / drag-and-drop uploads and configures per-context downloads.
- `--mcp-isolated`: Forces every agent (including the first) into its own isolated `BrowserContext` window instead of sharing the main browser window by default.
- `--mcp-max-sessions`, `--mcp-max-tabs-per-agent`, `--mcp-max-total-tabs`: Bounds multi-agent resource quotas.

## Capabilities & Completeness

- **Stateful & game-grade input**: Persistent held keys with OS key repeat (`autoRepeat`), millisecond-scheduled `input_sequence` (supporting keyboard, mouse clicks/moves, `mouse_wheel`, and `drag_and_drop`), dual-mode pixel + percentage (`0..100`) coordinates, speed-controlled (`speed` presets `slow`/`normal`/`fast`/`instant` or numeric px/s, `step_delay_ms`, auto-stepping) pointer & HTML5 `DataTransfer` + file `drag_and_drop`, touch gestures, and native Pointer Lock `mouse_move_relative`.
- **Event-driven modals & transfers**: Scoped pub/sub (`subscriptions/listen` over SSE + inline `pending_events` fallback) for JS `alert`/`confirm`/`prompt`/`beforeunload`, `file_chooser`, `download`, permissions, and HTTP auth with configurable auto-policies.
- **Shared main window + multi-agent isolation**: The primary agent reuses the main Argentum browser window (`isolated: false` default) with Tab Groups and session isolation hooks (`isolated: true` or `--mcp-isolated` supported on `session_create`/`tab_create`), while additional distinct agents automatically isolate into per-agent `BrowserContext`s (`Target.createBrowserContext`), alongside explicit tab transfer (`tab_transfer`) and TTL-based cooperative tab locking (`tab_lock`/`tab_unlock`).
- **Strictly on-demand video & audio streaming**: Zero active Chromium capturers when idle (`media_status`).
  - **Video & Screenshots**: `stream_video_start` supports native WebM (`vp9` / `av1` via `viz::ClientFrameSinkVideoCapturer`) and CDP `mjpeg` / `webp` at `360p`–`1080p` / `native` with mid-stream `stream_video_configure`; `screenshot` and `stream_video_burst` capture the unmodified surface first via `ControlBridge` `page.captureScreenshot` (`CopyFromSurface` + Skia post-capture resize, with Go bilinear fallback) so live page content is never resized before capture, supporting `webp`/`png`/`jpeg` plus `resolution` (`360p`–`1080p`/`native`) and `max_width`/`max_height`.
  - **Audio**: `stream_audio_start` (`ogg` Opus / `wav` / `pcm16`) and `audio_capture_clip` (inline MCP `AudioContent`) tap Chromium's pre-mute `CreateLoopbackStream` so agents hear audio even when PC speaker output is muted via `tab_set_muted` or `mute_local_output=true`.

## Patch Layering

All Chromium patches live additively under `argentum/patches/mcp/` and apply after `foreground-tabs/` in `argentum/patches/series`:

- `0001-add-argentum-control-bridge.patch`: Hooks `ControlBridgeExtraParts` into `chrome_browser_main.cc` / `chrome/browser/BUILD.gn`, adds `ARGENTUM_CDP_PIPE=1` startup/shutdown, Unix socket RPC server, `tab.setMuted`/`tab.getAudioState`, `tab.syncGroup`, `page.executeIsolatedWorld`, `page.captureScreenshot` (post-capture Skia resize + WebP/PNG/JPEG encode), and `input.relativeMouseMove`.
- `0002-add-on-demand-viz-video-and-audio-loopback.patch`: Adds `VizVideoSession` (`viz::ClientFrameSinkVideoCapturer` -> `VpxVideoEncoder` / `Av1VideoEncoder` -> `WebmMuxer`) and `TabAudioSession` (`CreateLoopbackStream` + optional `BindMuter` -> `AudioOpusEncoder` / PCM16).

## Verification Workflow

1. **Run Go unit tests**:

   ```sh
   cd argentum/go && go test -count=1 ./internal/... ./cmd/...
   ```

2. **Run MCP E2E suites** against `build/src/out/Default/chrome` (or override with `ARGENTUM_BIN`):

   ```sh
   cd argentum/go && go test -v -run TestMCP -timeout 300s ./e2e/...
   ```

3. **Run repository config validation**:

   ```sh
   uv run ./devutils/validate_config.py
   ```

## Related

- [Architecture & Layering](architecture.md) — Ownership boundaries and build integration.
- [Stealth & Fingerprint Masking](stealth.md) — `ARGENTUM_CONFIG` stealth baseline preserved across MCP tabs.
- [Foreground Tabs & Focus Isolation](foreground-tabs.md) — Unthrottled background execution and non-stalling screenshots.
- [Upstream Sync & Rebasing](rebasing.md) — Registered branch stacking order.
