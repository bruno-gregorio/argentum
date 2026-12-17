# Bundled MCP Server

Argentum bundles a pure-Go Model Context Protocol (MCP 2025-11-25) server inside the [Go launcher](../../argentum/go/cmd/argentum/main.go) (`argentum/go/internal/mcp/`) paired with an in-process Chromium C++ `ControlBridge` (`argentum/patches/mcp/`). It launches automatically alongside the browser without opening a Chromium remote debugging TCP port or passing `--remote-debugging-*` flags on the browser command line.

## Architecture & Transport

- **Env-var CDP pipe (`ARGENTUM_CDP_PIPE=1` / `ARGENTUM_CDP_PIPE_HANDLES`)**: `ControlBridgeExtraParts` opens Chromium's inherited pipe handler (`FD 3`/`FD 4` on POSIX, or inherited Win32 pipe handles via `ARGENTUM_CDP_PIPE_HANDLES` on Windows) in `PreMainMessageLoopRun`, keeping `--remote-debugging-port`, `--remote-debugging-pipe`, and `--remote-debugging-io-pipes` off the browser command line.
- **`ControlBridge` IPC (`ARGENTUM_CONTROL_SOCKET`)**: An internal UI-thread-dispatched `AF_UNIX` socket in Chromium (`chrome/browser/argentum/`, POSIX sockets on Linux/macOS and Winsock2 `AF_UNIX` on Windows) providing isolated-world JS execution, per-tab muting and audibility events, native Tab Group sync, Pointer Lock relative mouse deltas (`ForwardMouseEvent`), and on-demand Viz/Audio capture.
- **Discovery & stdio proxy**: Running instances advertise their bound URL and `ControlSocket` via `argentum-mcp.json` inside `--user-data-dir` (or config dir); `--mcp-stdio` bridges external stdio MCP clients to that running HTTP sidecar.

- **No access from web pages**: The server has no authentication, so it binds to loopback and keeps pages out in two ways:
  - Argentum refuses its own connections to the MCP port (`--enable-features=RestrictAbusePortsOnLocalhost:localhost_restrict_ports/<port>`), so pages inside it can neither call nor detect the server. Stream URLs therefore open in other players and browsers, not in an Argentum tab.
  - `/mcp` and `/open` answer `403` to any request with an `Origin` or `Sec-Fetch-Site` header, which every browser adds. Other routes require a loopback `Host` and, if present, a loopback `Origin`.

## CLI Flags

Parsed in [`argentum/go/cmd/argentum/launcher.go`](../../argentum/go/cmd/argentum/launcher.go). A [project config](configs.md) can set these per project:

- `--mcp-port=<P>` (default `10787`, from silver's atomic mass 107.87; `0` selects an ephemeral port): Preferred loopback port (`127.0.0.1`). By default, if a live Argentum MCP server already owns port `P`, the launcher opens its URLs as new tabs in that running instance and exits cleanly (`0`) without opening a new window or bumping ports.
- `--new-instance`: Starts a separate Argentum instance even when port `P` is already in use, scanning consecutive ports `P..P+N-1` up to `--mcp-max-ports`.
- `--mcp-max-ports=<N>` (default `9`, scanning `P..P+N-1`): Maximum candidate ports tested with `--new-instance` or `--mcp-port=0` before giving up cleanly (logging to stderr without terminating the browser).
- `--disable-mcp`: Execs Chromium directly with no MCP sidecar.
- `--mcp-stdio`: Runs a transparent JSON-RPC stdio-to-HTTP proxy targeting an existing Argentum instance on `--mcp-port` (auto-starting the background instance first if none is running on that port); accepts `--mcp-agent-id` and `--mcp-session-key`. After the browser is restarted, the next request goes to the instance that then runs on the same browser data folder, also on another port unless `--mcp-port` was given. It does not start one. Tabs of the old instance are gone.
- `--mcp-allow-upload-dir=<dir>`, `--mcp-download-dir=<dir>`: Restricts file chooser / drag-and-drop uploads and configures per-context downloads.
- `--mcp-dom-on-disk`: Writes `dom_mirror` files to the user data folder instead of RAM on Linux. Other systems always use the user data folder.
- `--mcp-isolated`: Forces every agent (including the first) into its own isolated `BrowserContext` while still sharing the instance's main browser window.
- `--mcp-max-sessions`, `--mcp-max-tabs-per-agent`, `--mcp-max-total-tabs`: Bounds multi-agent resource quotas.

### Running Without a Monitor

On Linux, the launcher checks the Wayland or X11 display Chromium would use. If there is no display server, or the session has no monitor, it logs the reason and starts headless with the regular profile. An explicit `--headless` or `--ozone-platform` disables this check. The mode is chosen once at startup, so connecting a monitor later requires a restart to get a window.

Headless runs, automatic or explicit, use a 1920x1080 screen instead of Chromium's 800x600. Override it with `--screen-info={<width>x<height>}`.

## Agents & Sessions

- **Agent ID**: Decides which tabs, logins, downloads, and settings a client has. It belongs to the client, not to the connection: clients with the same ID share everything, and clients without one are all the agent `default`. Subagents that use their parent's connection or command are therefore the same agent.
- **Setting the ID**: `--mcp-agent-id` with `--mcp-stdio`, the `X-Argentum-Agent-Id` header over HTTP, `_meta.agent_id` in the `initialize` request, or `session_create`, which changes it for the rest of the connection.
- **Logins**: The first agent uses the browser's main profile, which is kept on disk. Every other agent gets its own `BrowserContext`, like an incognito window: it starts empty and is deleted by `session_close` or when the browser closes. `--mcp-isolated` gives the first agent one too, and `isolated` in `session_create` or `tab_create` decides for a new agent.
- **Proxy**: `session_create` can give a new agent its own proxy. It cannot change later.
- **Permissions**: `permission_respond` applies to the calling agent's profile or `BrowserContext` only.
- **Session key**: Names a task of the agent (`--mcp-session-key`, `X-Argentum-Session-Key`, or `session_key`). Each task has its own tab group, but shares the agent's logins.
- **Default tab**: Tools called without `tab_id` use the newest tab of the task, or else of the agent.
- **Pages opened by a tab**: A popup or a link to a new tab becomes a tab of the same agent and task, and so its newest one. A tab that closes itself leaves `tabs_list`.
- **Admin**: A client that sends `X-Argentum-Role: admin`, or `_meta.role` `admin` in `initialize`, can use every agent's tabs. The server does not authenticate it, so agent IDs keep cooperating agents apart but are no protection against a hostile local program.

## Capabilities & Completeness

All 71 MCP tools are exposed unconditionally (no capability gating flags required):

- **Guidance for agents**: The server sends instructions when a client connects, and describes every tool and parameter. Both are in [`describe.go`](../../argentum/go/internal/mcp/describe.go) and [`tools.go`](../../argentum/go/internal/mcp/tools.go), and a test fails if a parameter has no description.
- **Read-only DOM XML mirror (`dom_mirror` + `argentum://tabs/<id>/dom.xml`)**: On-demand indented XML 1.0 mirror written as a `0o444` read-only `<tab_id>.xml` file (pruning `<script>`, `<style>`, comments, and long `data:` URIs by default), with the attributes of the page itself, form fields shown in their current state, optional `live: true` sync, and automatic cleanup on `action: "clear"`, `tab_close`, `session_close`, and agent disconnect. Live sync rewrites the file once the page has had no changes for 200 ms, so a page that keeps changing does not update it: use screenshots or the video stream there.
  - **Location**: On Linux, in a private folder in RAM under `$XDG_RUNTIME_DIR`, or else `/dev/shm`, removed when the browser closes. If Argentum is killed, it stays until you log out or restart. With `--mcp-dom-on-disk`, on other systems, or when neither folder is in RAM, in `<user-data-dir>/mcp-dom/`. `dom_mirror` returns the path.
- **Iframes**: Same-site, cross-site, sandboxed, and nested iframes work like the page itself.
  - **Pointer lock**: `mouse_move_relative` reaches the page or iframe that holds the lock, and fails if none does.
  - **Mirror**: Intent, from Bruno: "The desired behavior is for the iframe content to show up as nested content in the iframe tag." `dom_mirror` puts each iframe's `<html>` directly inside its `<iframe>` and leaves out the tag's fallback content. An iframe that could not be read has `data-ag-frame="unavailable"`.
  - **Snapshot**: `page_snapshot` lists content in reading order, marks checked boxes and radio buttons and selected options, and indents each iframe's content below it. `include_boxes` adds each element's position and size. `dom_query` returns the value of form fields, the main attributes, and `visible`; `find_in_page` also searches text fields and their placeholders, but not passwords.
  - **Refs, selectors, and text**: Refs work in any frame. `selector` and `text` arguments search the page first, then its iframes. Coordinates and boxes are always relative to the page, and `dom_query` adds `frame_url` to elements found in an iframe. A selector the page cannot parse fails at once.
  - **Scripts**: `eval_js` runs in the page unless `frame` gives the ref or selector of an `<iframe>`.
  - **Events**: Dialogs, file choosers, downloads, and network requests in iframes are reported for their tab. Chromium itself blocks JavaScript dialogs from iframes of another origin, except sandboxed ones with `allow-modals`.
  - **Implementation**: Chromium runs cross-site and sandboxed iframes in other processes, each with its own CDP session. [`frames.go`](../../argentum/go/internal/mcp/frames.go) tracks those sessions.
- **Stateful & game-grade input**: Persistent held keys with OS key repeat (`autoRepeat`), millisecond-scheduled `input_sequence` (supporting keyboard, mouse clicks/moves, `mouse_wheel`, and `drag_and_drop`), dual-mode pixel + percentage (`0..100`) coordinates, speed-controlled (`speed` presets `slow`/`normal`/`fast`/`instant` or numeric px/s, `step_delay_ms`, auto-stepping) pointer & HTML5 `DataTransfer` + file `drag_and_drop`, touch gestures, and native Pointer Lock `mouse_move_relative`.
- **Elements as targets**: Mouse tools, `touch_tap`, and `drag_and_drop` scroll a `ref` or `selector` into view and wait, for up to 1.5 seconds, until it stops moving. They fail if it is not visible. `mouse_click` and `touch_tap` return `covered_by` when another element is in front of the target and gets the click. `element_box` does not scroll.
- **Taps and held keys**: `key_press`, `mouse_click`, and `touch_tap` last 25 ms by default, so that a page that reads its input once per frame notices them. In `input_sequence`, a `key_press` right before another is released at once. `key_down` repeats like a keyboard, after 500 ms and then every 33 ms, unless `repeat_ms` says otherwise; `0` turns it off.
- **Typing (`key_press`, `key_down`, `input_sequence`)**: `key` accepts a key name (`Enter`), a DOM code (`KeyA`), or any single character. Characters on a US keyboard send their real key and Shift state; others (`é`, `日`) send the character without a DOM code. Unknown names are an error.
- **Navigation**: `navigate` returns the page's HTTP `status` once the document is parsed. `tab_create`, `reload`, `go_back`, and `go_forward` wait for that too, for up to 15 seconds.
- **Login prompts (`auth_respond`)**: HTTP Basic/Digest and proxy prompts raise `auth.required`, and `navigate` returns `auth_required` with the `auth_id`. Credentials reload the page; wrong ones raise a new prompt.
- **File pickers (`file_chooser_respond`)**: Answers `<input type=file>` and the File System Access API (`showOpenFilePicker`, `showSaveFilePicker`, `showDirectoryPicker`). Event `mode` is `selectSingle`, `selectMultiple`, `save`, or `directory`. Reading a chosen folder or changing an opened file then raises `permission.requested`; answer with `permission_respond` and `permission=file-system`.
- **Event-driven modals & transfers**: Scoped pub/sub (`subscriptions/listen` over SSE + inline `pending_events` fallback) for JS `alert`/`confirm`/`prompt`/`beforeunload`, `file_chooser`, `download`, permissions, and HTTP auth with configurable auto-policies. `dialog_configure` sets the dialog policy for the calling agent's tabs only; an admin's call sets the default for agents without their own. Mouse, keyboard, and touch tools, `eval_js`, and `navigate` from a page that asks to confirm leaving return at once when they open a dialog, with the dialog in `pending_events`. While a dialog is open, tools that need its page fail at once with an error that names the dialog; `screenshot`, `tab_close`, and `keys_release_all` still work. Downloads are per agent in the same way:
  - **Events**: `download.started`, `download.progress`, `download.completed`, and `download.failed` go to the agent whose tab started the download, or whose tab opened the page that did. `download_list` and `download_action` (`cancel`, `save_as`) only reach that agent's downloads.
  - **Settings**: `download_configure` sets the mode (`allow`, `allowAndName`, `deny`) and directory for the calling agent, also when agents share a browser profile. `mode: default` goes back to the server's settings. A download keeps the settings it began with.
  - **Files**: Chromium writes unfinished downloads to `--mcp-download-dir`, and the server moves each one to its agent's directory before reporting `download.completed`. `allow` adds ` (1)` to a name that is taken.
  - **Deny**: The server cancels the download and reports `download.failed` with `reason: denied`.
- **Console (`console_messages`)**: Returns `console.*` calls, uncaught errors, and the browser log of the page and its iframes. The first call for a tab turns on the CDP `Runtime` and `Log` domains, and also returns what Chromium still remembers of the current page. Tabs where it was never called keep `Runtime` off.
- **Shared main window + multi-agent isolation**: All profiles/agents on the same MCP port share one browser window (`TargetHandler::CreateTarget` reuses the main `BrowserWindowInterface` across `BrowserContext`s) with Tab Groups and isolated cookies/storage (`Target.createBrowserContext`), alongside explicit tab transfer (`tab_transfer`) and TTL-based cooperative tab locking (`tab_lock`/`tab_unlock`). Agents other than admins cannot close, lock, or unlock another agent's tab, answer its dialogs, or change or stop its streams.
- **Strictly on-demand video & audio streaming**: Zero active Chromium capturers when idle (`media_status`).
  - **Video & Screenshots**: `stream_video_start` supports native WebM (`vp9` / `av1` via `viz::ClientFrameSinkVideoCapturer`) and CDP `mjpeg` / `webp` at `360p`–`1080p` / `native` with mid-stream `stream_video_configure`; `screenshot` and `stream_video_burst` capture the unmodified surface first via `ControlBridge` `page.captureScreenshot` (`CopyFromSurface` + Skia post-capture resize, with Go bilinear fallback) so live page content is never resized before capture, supporting `webp`/`png`/`jpeg` plus `resolution` (`360p`–`1080p`/`native`) and `max_width`/`max_height`, which also apply to full-page, element, and area captures. `origin`, `scale_x`, and `scale_y` map viewport coordinates onto the image. `screenshot` first waits, for up to 250 ms, until the page has drawn its latest changes. An element is scrolled into view, and only its part in the viewport is captured. The open list of a `<select>` does not show.
  - **Viewport (`viewport_resize`)**: With a spoofed OS profile, the page keeps the profile's `devicePixelRatio`, touch points, pointer type, and user agent, whatever `device_scale_factor` and `mobile` say.
  - **Audio**: `stream_audio_start` (`ogg` Opus / `wav` / `pcm16`, where `http_url` serves the last two as WAV and `ws_url` as bare PCM16 samples) and `audio_capture_clip` (inline MCP `AudioContent`) tap Chromium's pre-mute `CreateLoopbackStream` so agents hear audio even when PC speaker output is muted via `tab_set_muted` or `mute_local_output=true`.

## Patch Layering

All Chromium patches live additively under `argentum/patches/mcp/` and apply after `foreground-tabs/` in `argentum/patches/series`:

- `0001-add-argentum-control-bridge.patch`: Hooks `ControlBridgeExtraParts` into `chrome_browser_main.cc` / `chrome/browser/BUILD.gn`, adds `ARGENTUM_CDP_PIPE=1` and Windows `ARGENTUM_CDP_PIPE_HANDLES` pipe startup/shutdown, cross-platform `AF_UNIX` RPC server (POSIX + Winsock2), `tab.setMuted`/`tab.getAudioState`, `tab.syncGroup`, `page.executeIsolatedWorld`, `page.captureScreenshot` (post-capture Skia resize + WebP/PNG/JPEG encode), and `input.relativeMouseMove`.
- `0002-add-on-demand-viz-video-and-audio-loopback.patch`: Adds `VizVideoSession` (`viz::ClientFrameSinkVideoCapturer` -> `VpxVideoEncoder` / `Av1VideoEncoder` -> `WebmMuxer`) and `TabAudioSession` (`CreateLoopbackStream` + optional `BindMuter` -> `AudioOpusEncoder` / PCM16).
- `0003-share-single-window-across-browser-contexts.patch`: Updates `TargetHandler::CreateTarget` and `DevToolsBrowserContextManager` so isolated `BrowserContext`s share the main `BrowserWindowInterface` on the same MCP port and dispose tabs cleanly without closing the shared window. Regular-profile tabs never reuse an Incognito window (the headless default without `--user-data-dir`); they open their own window instead.
- `0004-login-prompts-and-file-pickers.patch`: Reports Chrome's login prompts, intercepted File System Access pickers, and file permission prompts in agent tabs through `ControlBridge` (`auth.required`/`auth.respond`, `filePicker.opened`/`filePicker.respond`, `permission.requested`/`permission.respond`) instead of CDP, which cannot answer either.
- `0005-relative-mouse-moves-in-iframes.patch`: Sends `input.relativeMouseMove` to the page or iframe that holds the pointer lock, and reports an error if none does.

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
