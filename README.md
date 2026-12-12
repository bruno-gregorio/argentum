# Argentum

*A custom Chromium-based browser built on top of `ungoogled-chromium`, structured as a rebase-friendly downstream layer.*

## Vision & Guiding Principles

1. **Privacy-first foundation**: Built on the de-googled, privacy-respecting base of [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium).
2. **Rebase-first repository structure**: Keep downstream changes cleanly separated from upstream files so tracking new Chromium and `ungoogled-chromium` releases remains fast and low-conflict.
3. **Clean foundation for evolution**: Ready to grow with Argentum's own features, defaults, and UX changes as the project solidifies.

## Base Version

Argentum tracks its upstream Chromium target and patchset revision directly in repository metadata rather than hardcoding version numbers in documentation:

- [`chromium_version.txt`](chromium_version.txt) — Target Chromium version
- [`revision.txt`](revision.txt) — Upstream `ungoogled-chromium` revision on top of that Chromium version

## Repository Philosophy (Rebase-Friendly Split)

To keep upstream rebases simple, Argentum avoids modifying upstream files unnecessarily:

- **Argentum-owned additive files**: [`AGENTS.md`](AGENTS.md) and [`docs/argentum/`](docs/argentum/) (zero upstream conflict surface).
- **Intentional root overrides**: [`README.md`](README.md) and [`SUPPORT.md`](SUPPORT.md).
- **Upstream-owned files (kept untouched whenever possible)**: [`docs/`](docs/) (`*.md`), `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`, `utils/`, `devutils/`, `.github/`, [`CODEOWNERS`](CODEOWNERS), and [`LICENSE`](LICENSE).

See [Architecture & Layering](docs/argentum/architecture.md) for the full ownership boundary.

## Documentation

### Argentum Documentation

- [Architecture & Layering](docs/argentum/architecture.md) — Downstream layering model and file ownership boundaries
- [Upstream Sync & Rebasing](docs/argentum/rebasing.md) — How to keep `master` synced with upstream and rebase Argentum branches cleanly
- [Building Argentum](docs/argentum/building.md) — High-level build pipeline and source preparation
- [Contributing](docs/argentum/contributing.md) — Branching, commit hygiene, and local validation checks
- [Support](SUPPORT.md) — Issue reporting and troubleshooting guidance

### Inherited Upstream (`ungoogled-chromium`) Reference

These documents remain untouched from upstream to avoid rebase conflicts and serve as reference for inherited behavior and tooling:

- [Upstream Design](docs/design.md) — Patch system, binary pruning, domain substitution, and packaging overview
- [Upstream Building Guide](docs/building.md) — Full Chromium build integration steps
- [Inherited Flags & Switches](docs/flags.md) — Command-line switches and `chrome://flags` entries
- [Inherited Default Settings](docs/default_settings.md) — Modified default browser settings
- [Upstream Developing & Quilt Workflow](docs/developing.md) — Refreshing `quilt` patches across Chromium updates
- [Upstream Platform Repositories](docs/platforms.md) — Platform-specific packaging repositories

## Quick Start (Building)

Argentum currently builds using the inherited `ungoogled-chromium` pipeline (download/unpack Chromium, prune binaries, apply patches, substitute domains, bootstrap GN, and compile with Ninja).

See [Building Argentum](docs/argentum/building.md) and the [Upstream Building Guide](docs/building.md) for step-by-step commands.

## Credits & Attribution

Argentum builds upon the work of:

- [ungoogled-chromium](https://github.com/ungoogled-software/ungoogled-chromium)
- [The Chromium Project](https://www.chromium.org/)
- Upstream patchsets integrated by `ungoogled-chromium`:
  - [Inox patchset](https://github.com/gcarq/inox-patchset)
  - [Bromite](https://github.com/bromite/bromite)
  - [Debian Chromium](https://tracker.debian.org/pkg/chromium)
  - [Iridium Browser](https://iridiumbrowser.de/)

## License

BSD-3-Clause. See [LICENSE](LICENSE).
