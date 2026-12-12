# Building Argentum

Argentum currently builds with the inherited `ungoogled-chromium` pipeline without custom build steps.

## Build Configuration Files

- [`chromium_version.txt`](../../chromium_version.txt) — Target Chromium version.
- [`revision.txt`](../../revision.txt) — Upstream `ungoogled-chromium` revision.
- [`flags.gn`](../../flags.gn) — Shared baseline GN flags (supplement with platform-specific flags as needed).

## Build Procedure

Query [Upstream Building Guide](../building.md) for the step-by-step commands to download Chromium, prune binaries, apply patches, substitute domains, bootstrap GN, and compile with Ninja.

## Platform Packaging

Query [Upstream Platform Repositories](../platforms.md) for OS-specific build flags, patches, and packaging scripts not included in this base repository.

## Exceptions

- **Out-of-memory failures during linking or compilation**: Reduce Ninja parallelism with `-j` or add swap space, as noted in [Upstream Building Guide](../building.md).
