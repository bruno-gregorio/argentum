# Foreground Tabs & Focus Isolation

Argentum keeps every browser tab running at foreground visibility, focus, timer frequency, and renderer priority while preventing browser windows from stealing OS focus from active desktop applications.

## Switches & Isolation

Two independent switches are enabled by default in Argentum builds and can be disabled at runtime without recompiling:

- **Foreground tab behavior (`--all-tabs-foreground`)**: Keeps all tabs visible (`visibilityState === "visible"`), focused (`document.hasFocus()`), unoccluded, unthrottled, and immune to tab discarding/freezing; disable with `--disable-all-tabs-foreground` or `--all-tabs-foreground=0`.
- **OS focus stealing prevention (`--disable-focus-stealing`)**: Converts window activation requests (`Widget::Show`, `Widget::Activate`, CDP `BringToFront`/`ActivateTarget`, `window.focus()`) into inactive show operations whenever Argentum is not already the active OS application. Headless windows are exempt, since they have no OS focus to steal and would otherwise stay inactive; disable with `--allow-focus-stealing` or `--disable-focus-stealing=0`.
- **Headless hardware GPU acceleration (default on)**: Keeps hardware GPU acceleration enabled in headless mode instead of appending `--disable-gpu`, using surfaceless ANGLE `gl-egl` on Linux `Ozone/Headless` and native D3D11/Metal on Windows/macOS; override with `--disable-gpu`, `--enable-unsafe-swiftshader`, `--use-gl`, or `--use-angle`.
- **Headless color scheme**: Headless reports a light color scheme because it loads no desktop theme; pass `--force-dark-mode` for dark.

## Patch Layering

All patches live additively under `argentum/patches/foreground-tabs/` and register in `argentum/patches/series` after `stealth/`:

- **Headless GPU default (`0000-enable-headless-gpu-by-default.patch`)**: Updates `ConfigureHeadlessSwiftShaderCommandLine` and its callers in `headless_mode_init.cc` / `headless_content_main_delegate.cc` to keep hardware GPU acceleration enabled by default in headless mode (selecting surfaceless ANGLE `gl-egl` on Linux `Ozone/Headless` when no `--use-gl`/`--use-angle` is specified) while still honoring `--disable-gpu` and `--enable-unsafe-swiftshader`.

- **Visibility (`0001-all-tabs-visible.patch`)**: Treats every `WebContentsImpl` as visibly captured when `--all-tabs-foreground` is active.
- **Page focus (`0002-always-focused-pages.patch`)**: Initializes `RenderWidgetHostImpl` with internal focus emulation enabled and blocks page-level `Blur()`, `SetPageFocus(false)`, and `SetActive(false)` transitions. `document.hasFocus()` also answers `true` in the main frame before the browser's focus message arrives, so the first script on a page never sees an unfocused tab.
- **Occlusion & throttling defaults (`0003-disable-occlusion-and-throttling-defaults.patch`)**: Disables Windows/macOS window occlusion features and embeds `--disable-background-timer-throttling`, `--disable-renderer-backgrounding`, `--disable-backgrounding-occluded-windows`, `--disable-ipc-flooding-protection`, `IntensiveWakeUpThrottling` off, and `ProcessPerSiteUpToMainFrameThreshold` off.
- **Discard & freezing (`0004-disable-discard-and-freezing.patch`)**: Rejects tab discarding in `DiscardEligibilityPolicy::CanDiscard*` and disables Freezing / Memory Saver / Battery Saver defaults.
- **OS focus stealing (`0005-prevent-os-focus-stealing.patch`)**: Suppresses OS window activation in Views (`ui/views/widget/widget.cc`) plus X11, Wayland, Windows, and macOS native window bridges when Argentum is inactive.
- **Presentation callback bounds (`0006-cap-presentation-callback-buffers.patch`)**: Evicts the oldest stale presentation-time callback entries once `cc::PresentationTimeCallbackBuffer::kMaxBufferSize` is reached when `--all-tabs-foreground` is active, preventing renderer `DCHECK` crashes and unbounded queue growth on continuously mutating background/occluded tabs.
- **Non-stalling background screenshots (`0007-non-stalling-background-screenshots.patch`)**: Enables the `LocalSurfaceId`-based surface capture path in `RenderWidgetHostImpl::GetSnapshotFromBrowser` when `--all-tabs-foreground` is active so CDP `Page.captureScreenshot` never stalls waiting for display presentation feedback on unpresented background tabs.
- **Headless window parity (`0008-headless-window-parity.patch`)**: Lets headless open several URLs at once, accept URLs from later launches on the same profile, and record first run so a later windowed launch restores the session. One-shot commands such as `--dump-dom` keep Chromium's single-target, separate-process behavior.
- **Frame rate (`0009-full-frame-rate-in-background-tabs.patch`)**: Keeps `requestAnimationFrame` at full rate in background tabs. The display compositor otherwise slows down pages whose frames are not shown.
- **Pointer lock (`0010-pointer-lock-in-every-tab.patch`)**: Lets a page lock the pointer in headless mode and in background tabs, with one lock per tab. The lock leaves the system cursor alone, and `exitPointerLock()` and Escape release it. The active tab of a window still locks the real cursor and, as in Chromium, loses the lock when another tab becomes active. On macOS, only the active tab can lock the pointer.

## Operational Trade-offs

- Background animations and timers continue running across all tabs, increasing CPU, GPU, and RAM consumption with large tab counts; close or recycle finished tabs in the orchestrator.
- Because `blur` and `visibilitychange` are suppressed, sites that save drafts on blur, pause media, or enforce a single active session per browser may behave as if multiple tabs are simultaneously foregrounded; mute tabs in automation and isolate accounts when needed.
- Modal dialogs such as `beforeunload` or `alert()` may open behind active desktop apps when OS focus stealing is suppressed; agents answer them with the `dialog_handle` [MCP tool](mcp.md), or automatically with `dialog_configure`.
- Keep automation profiles separate from personal browsing data, because clipboard, fullscreen, and permission gates observe pages as visible and focused.

## TDD Verification Workflow

1. **Start the mock detection dev server** to inspect `/sites/foreground-tabs` interactively:

   ```sh
   cd argentum/go && go run ./cmd/detect-server
   ```

2. **Run Go unit tests**:

   ```sh
   cd argentum/go && go test -v ./internal/... ./cmd/...
   ```

3. **Run the foreground-tabs E2E suite** against `build/src/out/Default/chrome` (or override with `ARGENTUM_BIN`):

   ```sh
   cd argentum/go && go test -v -run TestForegroundTabs -timeout 120s ./e2e/...
   ```

## Related

- [Architecture & Layering](architecture.md) — Ownership boundaries for `argentum/` and upstream paths.
- [Stealth & Fingerprint Masking](stealth.md) — Identity patches, Go launcher, and E2E test server.
- [Upstream Sync & Rebasing](rebasing.md) — Branch stacking order and squash workflow.
