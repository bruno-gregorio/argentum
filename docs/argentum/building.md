# Building Argentum

Argentum currently builds with the inherited `ungoogled-chromium` pipeline without custom build steps.

## Build Configuration Files

- [`chromium_version.txt`](../../chromium_version.txt) — Target Chromium version.
- [`revision.txt`](../../revision.txt) — Upstream `ungoogled-chromium` revision.
- [`flags.gn`](../../flags.gn) — Shared baseline GN flags (supplement with platform-specific flags as needed).

## Build Procedure

Query [Upstream Building Guide](../building.md) for the step-by-step commands to download Chromium, prune binaries, apply patches, substitute domains, bootstrap GN, and compile with Ninja.

## Build Environment

Query [environment.md](environment.md) for the `uv` Python workflow and the Ubuntu 24.04 Podman container used for Linux builds.

## Platform Packaging

Query [Upstream Platform Repositories](../platforms.md) for OS-specific build flags, patches, and packaging scripts not included in this base repository.

## Branding Integration

Query [branding.md](branding.md) for applying Argentum's icons to `build/src` before running `gn gen`.

## Exceptions

- **Out-of-memory failures during linking or compilation**: Reduce Ninja parallelism with `-j` or add swap space, as noted in [Upstream Building Guide](../building.md).
