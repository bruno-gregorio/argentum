# Building Argentum

Argentum uses an automated, resumable 8-stage Linux build pipeline ([`scripts/build_linux.py`](../../scripts/build_linux.py)) layered on `ungoogled-chromium` inside an Ubuntu 24.04 container, producing a self-contained `.AppImage` that bundles Chromium with the static Go launcher and MCP server.

## Prerequisites

- Linux `x86_64` host with Podman (recommended) or Docker (`CONTAINER_ENGINE=docker`).
- `100+ GB` of free disk space for Chromium sources, toolchain artifacts, and `out/Default`.
- `16+ GB` of RAM plus swap recommended for Clang/LLD linking.
- [`uv`](https://docs.astral.sh/uv/) installed on the host when running helper or validation scripts outside the container.

## Build Configuration Files

- [`chromium_version.txt`](../../chromium_version.txt) — Target Chromium version.
- [`revision.txt`](../../revision.txt) — Upstream `ungoogled-chromium` revision.
- [`flags.gn`](../../flags.gn) — Upstream baseline GN flags.
- [`argentum/config/flags.linux.gn`](../../argentum/config/flags.linux.gn) — Argentum Linux GN overrides (`proprietary_codecs`, Clang/LLD, PipeWire, VA-API, Rust/Crubit).
- [`argentum/config/flags.linux.official.gn`](../../argentum/config/flags.linux.official.gn) — Official build overrides (`is_official_build=true`, `use_thin_lto=true`) appended when `--official` is passed.
- [`argentum/patches/series`](../../argentum/patches/series) — Additive patch stack (`linux/`, `stealth/`, `foreground-tabs/`, `mcp/`) applied after upstream [`patches/series`](../../patches/series).
- [`scripts/build_linux.py`](../../scripts/build_linux.py) — Resumable, `nice`/`ionice`-throttled 8-stage build orchestrator.
- [`scripts/package_appimage.py`](../../scripts/package_appimage.py) — Compiles the static Go launcher/MCP server (`CGO_ENABLED=0`) and packages `out/Default` into `build/dist/`.

## Build Procedure

1. **Build the Ubuntu 24.04 container image**:

   ```sh
   ./scripts/container.sh build
   ```

2. **Run the full throttled Linux build pipeline** (executes the 8 resumable preparation stages — download/unpack + Crubit, binary pruning + upstream/Argentum patches, domain substitution, branding, Rustup toolchain, GN args, LLVM/Crubit setup, GN bootstrap + `gn gen` — then compiles `chrome` with Ninja and packages the AppImage):

   ```sh
   ARGENTUM_CPUS=4 ARGENTUM_MEMORY=14g ARGENTUM_MEMORY_SWAP=22g ARGENTUM_CPU_SHARES=128 \
     ./scripts/container.sh build-browser --jobs 4 --load-limit 4
   ```

3. **Customize the pipeline with `build_linux.py` flags** (passed directly after `build-browser`):
   - `--jobs <N>` / `--load-limit <F>`: Set Ninja/Cargo/GN parallelism and load average limit (default `4`).
   - `--official`: Append [`argentum/config/flags.linux.official.gn`](../../argentum/config/flags.linux.official.gn) (`is_official_build=true`, `use_thin_lto=true`).
   - `--gn-only`: Stop after `gn gen` without running Ninja.
   - `--skip-package`: Compile `chrome` without running `package_appimage.py`.
   - `--with-chromedriver`: Also build the `chromedriver` Ninja target.
   - `--no-low-priority`: Disable `nice -n 19` and `ionice -c 3` CPU/I/O throttling.

4. **Repackage an already-built `build/src/out/Default` into `build/dist/Argentum-<version>-<revision>-x86_64.AppImage`**:

   ```sh
   ./scripts/container.sh appimage
   ```

5. **Iterate on the Go launcher and MCP server without rebuilding Chromium**:

   ```sh
   cd argentum/go && go test -count=1 ./internal/... ./cmd/...
   ```

## Exceptions

- **Out-of-memory failures during linking or compilation**: Lower `--jobs` and `--load-limit`, increase `ARGENTUM_MEMORY` / `ARGENTUM_MEMORY_SWAP` (or host swap), as also noted in [Upstream Building Guide](../building.md).
- **Using Docker instead of Podman**: Prefix container commands with `CONTAINER_ENGINE=docker`, for example `CONTAINER_ENGINE=docker ./scripts/container.sh build-browser`.
- **Re-running a completed preparation stage**: `scripts/build_linux.py` tracks stages with stamp files in `build/src/` (such as `.downloaded.stamp`, `.patched.stamp`, `.domsub.stamp`, `.branded.stamp`, `.rustup.stamp`, `.toolchain.stamp`); remove the relevant stamp file (or clean `build/src`) before re-running `build-browser`.

## Build Environment

Query [environment.md](environment.md) for the `uv` Python workflow and the Ubuntu 24.04 Podman/Docker container details.

## Platform Packaging

Query [Upstream Platform Repositories](../platforms.md) for OS-specific build flags, patches, and packaging scripts not included in this base repository.

## Branding Integration

Query [branding.md](branding.md) for applying Argentum's icons and text strings to `build/src` before running `gn gen`.

## Upstream Reference

Query [Upstream Building Guide](../building.md) for manual step-by-step Chromium build commands outside the automated Linux pipeline.
