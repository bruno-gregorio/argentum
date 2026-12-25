# Argentum

<img src="assets/branding/argentum-logo.svg" alt="Argentum logo" width="128" height="128">

An AI-agent-native, stealth-hardened Chromium browser built as a rebase-friendly downstream layer on top of [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium). Argentum bundles a pure-Go Model Context Protocol (MCP) server, an in-process C++ `ControlBridge`, engine-level fingerprint masking, and always-foreground/non-focus-stealing tab execution into a single self-contained Linux AppImage — with zero Python or Node.js runtime dependencies and zero `--remote-debugging-*` flags on the command line.

## Key Features

- **Bundled Pure-Go MCP Server & C++ `ControlBridge`** ([docs/argentum/mcp.md](docs/argentum/mcp.md)):
  - Auto-starts an MCP `2025-11-25` HTTP/SSE sidecar on `127.0.0.1:10787` (reusing the running instance/window on that port by default unless `--new-instance` is passed, with a `--mcp-stdio` proxy that auto-starts an instance when none is running), exposing 71 tools out of the box with no capability flags and an on-demand read-only DOM XML mirror (`dom_mirror` / `argentum://tabs/<id>/dom.xml`).
  - Connects to Chromium over an inherited env-var CDP pipe (`ARGENTUM_CDP_PIPE=1`) and an internal Unix domain socket (`ARGENTUM_CONTROL_SOCKET`), keeping `--remote-debugging-port` and `--remote-debugging-pipe` completely off `/proc/<pid>/cmdline`.
  - Supports multi-agent isolation inside a single shared browser window: all profiles/agents on the same MCP port share one window (`TargetHandler` + Tab Groups), while additional agents isolate cookies/storage into per-agent `BrowserContext`s (or force full isolation with `--mcp-isolated`), backed by `tab_transfer` and TTL-bounded `tab_lock`/`tab_unlock`.
  - Delivers stateful, game-grade input: persistent held keys with OS key repeat, millisecond-scheduled `input_sequence`, dual pixel/percentage (`0..100`) coordinates, speed-controlled pointer and HTML5/file `drag_and_drop`, touch gestures, and native Pointer Lock `mouse_move_relative`.
  - Provides strictly on-demand media capture (zero active capturers when idle): native Viz WebM (`vp9`/`av1`) and MJPEG/WebP streaming, unmodified-surface screenshots (`CopyFromSurface` + post-capture resize), and pre-mute `AudioLoopback` (`ogg` Opus / `wav` / `pcm16`) so agents hear audio even when local PC speakers are muted.
  - Streams event-driven notifications over SSE for JS dialogs (`alert`/`confirm`/`prompt`/`beforeunload`), file choosers, downloads, permissions, and HTTP auth with configurable auto-policies.
- **Per-Project Configs** ([docs/argentum/configs.md](docs/argentum/configs.md)):
  - An `argentum.yaml` or `argentum.json` in a project's folder replaces launcher flags and gives the project its own logins, spoofed computer, proxy, and headless screen.
  - Extensions are listed once for all projects, and each project can turn them on or off.
- **C++ Engine-Level Stealth & Fingerprint Masking** ([docs/argentum/stealth.md](docs/argentum/stealth.md)):
  - Applies runtime identity overrides from `ARGENTUM_CONFIG` directly inside Chromium, Blink, and V8 C++ — avoiding detectable JavaScript prototype wrappers and command-line flag leaks.
  - Masks automation/CDP/V8 inspector artifacts, Chrome brand User-Agent & Client Hints, Navigator, Screen/CSS media/Touch, Timezone/Locale/Geolocation, WebRTC IP leaks, deterministic seeded Canvas & Audio noise, WebGL/WebGPU metadata, OS font allowlists, MediaDevices, and speech synthesis voices.
  - Includes a static `CGO_ENABLED=0` Go launcher that synthesizes coherent OS/hardware personas (`--argentum-profile --argentum-os=windows|macos|linux --argentum-seed=<n>`) and auto-aligns timezone, locale, coordinates, and WebRTC IP to an HTTP or SOCKS5 proxy exit (`--argentum-geoip`).
- **Always-Foreground Tabs & OS Focus Isolation** ([docs/argentum/foreground-tabs.md](docs/argentum/foreground-tabs.md)):
  - `--all-tabs-foreground` (enabled by default) keeps every tab `visibilityState === "visible"`, `document.hasFocus() === true`, unoccluded, unthrottled, and immune to tab discarding or freezing, with non-stalling background screenshots, bounded presentation callback buffers, and hardware GPU acceleration enabled by default in headless mode.
  - `--disable-focus-stealing` (enabled by default) suppresses OS window activation across Views, X11, Wayland, Windows, and macOS so background agent fleets never hijack the operator's active desktop window.
- **De-Googled & Rebase-First Architecture** ([docs/argentum/architecture.md](docs/argentum/architecture.md), [docs/argentum/rebasing.md](docs/argentum/rebasing.md)):
  - Inherits `ungoogled-chromium`'s binary pruning, domain substitution, and removal of Google background services and telemetry.
  - Keeps all Argentum C++ patches (`argentum/patches/`), GN flags (`argentum/config/`), and Go runtime code (`argentum/go/`) additive so upstream Chromium updates rebase cleanly.

## How Argentum Compares

Argentum targets autonomous AI agents and stealth browser workloads running locally or in self-hosted environments with zero external wrappers.

| Feature | **Argentum** | **Playwright / Puppeteer + stealth plugins** | **Camoufox** | **Lightpanda** | **Browserless / Cloud Browsers** | **ungoogled-chromium / Chrome** |
| :--- | :--- | :--- | :--- | :--- | :--- | :--- |
| **Engine** | Chromium (`ungoogled-chromium`) | Chromium / multi-engine | Gecko (Firefox) | Zig custom DOM + V8 | Managed Chromium / Playwright | Chromium |
| **Native MCP** | Built-in Go MCP `2025-11-25` sidecar + `--mcp-stdio` (71 tools) | External MCP wrappers | External MCP wrappers | External / CDP | Hosted or external MCP | None |
| **Stealth Approach** | C++ engine hooks (`ARGENTUM_CONFIG`) + env CDP pipe (no `--remote-debugging-*` cmdline flags) | JS prototype injection + CDP flags | C++ Firefox anti-detect patches | Headless-first, minimal JS surface | Cloud stealth tiers | None (standard browser fingerprint) |
| **Background Tabs & OS Focus** | Always-foreground (`--all-tabs-foreground`) + OS focus-steal prevention | Throttles background tabs & steals OS focus unless custom-patched | Standard tab throttling / OS focus | Headless only | Container-managed | Throttles background tabs & steals OS focus |
| **On-Demand Video / Pre-Mute Audio** | Built-in Viz WebM (`vp9`/`av1`) & pre-mute `AudioLoopback` (0 idle overhead) | External / CDP screencast only | External | None (no full rendering/media) | Container / recording APIs | None |
| **Distribution** | Self-contained Linux AppImage (`CGO_ENABLED=0` Go + Chromium) | Node.js / Python SDK + browser binaries | Python / binary bundle | Single lightweight binary | SaaS / Docker containers | Desktop packages |

- **When to choose an alternative**:
  - Choose **Camoufox** when you specifically need a Firefox/Gecko fingerprint rather than Chromium.
  - Choose **Lightpanda** for ultra-low-RAM headless DOM scraping that does not need full pixel rendering, WebGPU/WebGL, video, or audio.
  - Choose **Browserless** when you want managed cloud elasticity and fleet hosting instead of self-hosted execution.
  - Choose **ungoogled-chromium** or **Chrome** for everyday human browsing.

## Why Argentum Is Not Good for Humans

Argentum is purposefully engineered as an execution runtime for AI agents and automated pipelines, making it a poor daily-driver browser for human users.

- **High CPU, GPU, RAM, and battery drain with multiple tabs**: `--all-tabs-foreground` keeps every background tab running at full foreground timer frequency and renderer priority, disabling timer throttling, Memory Saver, Battery Saver, tab freezing, and tab discarding.
- **Broken human tab-switching semantics**: Suppressing `blur` and `visibilitychange` events means background tabs will not pause videos when you switch away, auto-save-on-blur forms may not trigger, and single-active-tab web apps behave as if every tab is simultaneously active.
- **Windows intentionally refuse to come to the front**: `--disable-focus-stealing` suppresses OS window activation, so opening links from another desktop app or triggering `alert()`/`beforeunload` dialogs can leave windows and prompts hidden behind your current application.
- **Always-on local automation control plane**: By default, Argentum launches a loopback MCP server (`127.0.0.1:10787`) and `ControlBridge`, while pages observe visible and focused state for clipboard, fullscreen, and permission gates — never mix personal browsing profiles, saved passwords, or sessions with automation instances.
- **Fingerprint masking clashes with daily convenience**: Spoofing OS identity, GPU strings, font allowlists, timezone, locale, geolocation, media devices, and WebRTC IPs is designed for coherent agent personas, not for native desktop font rendering, accurate local maps, or frictionless video calls.
- **No consumer QoL or auto-updates**: Argentum inherits `ungoogled-chromium`'s removal of Google Sync, Safe Browsing, one-click Chrome Web Store installs, and background auto-updates without adding consumer conveniences such as built-in ad-blocking.

For human browsing, use [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium), Firefox, or Brave. When interactively debugging an Argentum automation profile, you can pass `--disable-all-tabs-foreground`, `--allow-focus-stealing`, and `--disable-mcp`.

## Building from Source

Argentum builds reproducibly inside an Ubuntu 24.04 Podman (or Docker) container via [`scripts/container.sh`](scripts/container.sh) and [`scripts/build_linux.py`](scripts/build_linux.py), outputting a portable `.AppImage`.

- **Prerequisites**: Linux `x86_64` host, Podman (recommended) or Docker (`CONTAINER_ENGINE=docker`), `100+ GB` free disk space, and `16+ GB` RAM + swap recommended for Chromium linking.

1. **Build the Ubuntu 24.04 container image**:

   ```sh
   ./scripts/container.sh build
   ```

2. **Run the resumable 8-stage Linux build pipeline** (downloads Chromium, prunes binaries, applies upstream + `argentum/patches/`, runs domain substitution and branding, installs Rustup/Crubit, generates GN build files, compiles `chrome`, and packages the AppImage; add `--official` for an official ThinLTO build, or `--skip-package`, `--gn-only`, `--with-chromedriver`):

   ```sh
   ARGENTUM_CPUS=4 ARGENTUM_MEMORY=14g ARGENTUM_MEMORY_SWAP=22g ARGENTUM_CPU_SHARES=128 \
     ./scripts/container.sh build-browser --jobs 4 --load-limit 4
   ```

3. **Launch the packaged AppImage** (`build/dist/Argentum-<version>-<revision>-x86_64.AppImage`):

   ```sh
   # Default launch (starts bundled MCP server on http://127.0.0.1:10787)
   ./build/dist/Argentum-*-x86_64.AppImage

   # Synthesized Windows stealth persona + SOCKS5 GeoIP alignment
   ./build/dist/Argentum-*-x86_64.AppImage \
     --argentum-profile --argentum-os=windows --argentum-seed=133742 \
     --proxy-server=socks5://user:pass@127.0.0.1:1080 \
     --argentum-geoip --argentum-geoip-db=/path/to/GeoLite2-City.mmdb

   # Bridge an external stdio MCP client to the running instance
   ./build/dist/Argentum-*-x86_64.AppImage --mcp-stdio
   ```

4. **Iterate on the Go launcher and MCP server without rebuilding Chromium**:

   ```sh
   cd argentum/go && go test -count=1 ./internal/... ./cmd/...
   ```

Query [docs/argentum/building.md](docs/argentum/building.md) and [docs/argentum/environment.md](docs/argentum/environment.md) for GN configs, stage stamps, Docker usage, and AppImage packaging details.

## Base Version

- [`chromium_version.txt`](chromium_version.txt) — Target Chromium version.
- [`revision.txt`](revision.txt) — Upstream `ungoogled-chromium` revision.

## Documentation

- [docs/argentum/mcp.md](docs/argentum/mcp.md) — Bundled Go MCP server, C++ `ControlBridge`, CLI flags, capabilities, and E2E verification.
- [docs/argentum/configs.md](docs/argentum/configs.md) — Per-project `argentum.json`/`argentum.yaml` settings and separate logins.
- [docs/argentum/stealth.md](docs/argentum/stealth.md) — `ARGENTUM_CONFIG` contract, Go launcher profile/GeoIP flags, and mock detection TDD workflow.
- [docs/argentum/foreground-tabs.md](docs/argentum/foreground-tabs.md) — Always-foreground tabs, OS focus isolation, patch layers, and operational trade-offs.
- [docs/argentum/building.md](docs/argentum/building.md) — Automated 8-stage Linux build pipeline, GN configs, and AppImage packaging.
- [docs/argentum/environment.md](docs/argentum/environment.md) — `uv` Python workflow and Ubuntu 24.04 Podman/Docker build container.
- [docs/argentum/architecture.md](docs/argentum/architecture.md) — Ownership boundaries and additive patch/runtime layering.
- [docs/argentum/rebasing.md](docs/argentum/rebasing.md) — `master`/`main` branching model, registered squashable feature branches, and upstream syncing.
- [docs/argentum/branding.md](docs/argentum/branding.md) — Canonical logo assets, color palette, and `scripts/apply_branding.py`.
- [docs/argentum/contributing.md](docs/argentum/contributing.md) — Git hooks setup, squash-only `main` etiquette, branch rules, and local validation checks.
- [SUPPORT.md](SUPPORT.md) — Pre-report checks and issue routing between Argentum, `ungoogled-chromium`, and Chromium.

## Upstream Reference Documentation

Upstream `ungoogled-chromium` docs remain untouched in `docs/` to avoid rebase conflicts:

- [docs/design.md](docs/design.md) — Patch system, binary pruning, domain substitution, and packaging.
- [docs/building.md](docs/building.md) — Step-by-step Chromium build integration commands.
- [docs/flags.md](docs/flags.md) — Inherited command-line switches and `chrome://flags` entries.
- [docs/default_settings.md](docs/default_settings.md) — Inherited default browser setting changes.
- [docs/developing.md](docs/developing.md) — GNU Quilt patch refresh workflow.
- [docs/platforms.md](docs/platforms.md) — Platform-specific packaging repositories.

## Credits

- [ungoogled-chromium](https://github.com/ungoogled-software/ungoogled-chromium)
- [The Chromium Project](https://www.chromium.org/)
- [Inox patchset](https://github.com/gcarq/inox-patchset), [Bromite](https://github.com/bromite/bromite), [Debian Chromium](https://tracker.debian.org/pkg/chromium), and [Iridium Browser](https://iridiumbrowser.de/)

## License

Distributed under the BSD-3-Clause license. See [LICENSE](LICENSE) for full terms and copyright notices.
