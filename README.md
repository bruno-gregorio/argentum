# Argentum

<img src="assets/branding/argentum-logo.svg" alt="Argentum logo" width="128" height="128">

Custom Chromium-based browser built as a rebase-friendly downstream layer on top of [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium).

## Principles

- **Privacy-first base**: Built on the de-googled foundation of `ungoogled-chromium`.
- **Rebase-first layering**: Downstream files stay separated from upstream files so Chromium updates remain low-conflict.
- **Minimal starting point**: Clean foundation ready for Argentum's own features, defaults, and UX changes.

## Base Version

- [`chromium_version.txt`](chromium_version.txt) — Target Chromium version.
- [`revision.txt`](revision.txt) — Upstream `ungoogled-chromium` revision.

## Architecture & Ownership

Argentum leaves upstream files untouched wherever possible and places downstream docs in `docs/argentum/`. Query [docs/argentum/architecture.md](docs/argentum/architecture.md) for the full ownership boundary and conflict policy.

## Upstream Rebasing

Query [docs/argentum/rebasing.md](docs/argentum/rebasing.md) for the `master`/`main` branching model, registered squashable feature branches, and syncing with upstream `ungoogled-chromium`.

## Building

Argentum currently builds with the inherited `ungoogled-chromium` pipeline and targets AppImage as its primary Linux distribution artifact. Query [docs/argentum/building.md](docs/argentum/building.md) for build entry points, AppImage packaging, and config files.

## Build Environment

Query [docs/argentum/environment.md](docs/argentum/environment.md) for standardized Python execution via `uv` and the reproducible Ubuntu 24.04 Podman build container.

## Branding

Query [docs/argentum/branding.md](docs/argentum/branding.md) for the canonical logo assets, color palette, and build icon injection script.

## Contributing

Query [docs/argentum/contributing.md](docs/argentum/contributing.md) for branching rules, commit hygiene, and local validation checks.

## Support

Query [SUPPORT.md](SUPPORT.md) for pre-report checks and issue routing between Argentum, `ungoogled-chromium`, and Chromium.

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
