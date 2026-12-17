# AGENTS.md

Agent instructions for Argentum, an AI-agent-native, stealth-hardened Chromium fork layered on [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium).

## Rebase-First Rules

- Never commit, merge, or cherry-pick directly onto `master` or `main` (and never bypass `.githooks/` with `--no-verify`). `master` strictly mirrors upstream `ungoogled-chromium`.
- `main` holds strictly one squashed commit per registered feature branch above `master`, regenerated exclusively via `uv run ./scripts/rebuild_main_squash.py --restack`; develop on the owning feature branch and enable tracked hooks via `uv run ./scripts/install_git_hooks.py` (blocks direct `main`/`master` commits, cross-branch merge conflicts, and Chromium patch conflicts).
- Keep diffs minimal and additive; prefer new files over editing upstream-owned files.
- Do not edit upstream-owned files (`docs/*.md`, `LICENSE`, `utils/`, `devutils/`, `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`) unless explicitly requested.
- `README.md`, `SUPPORT.md`, `.gitignore`, `CODEOWNERS`, and `.github/` are Argentum-owned overrides (`shell.nix` and `.requirements.txt` are intentionally removed).
- Place Argentum docs in `docs/argentum/` and layer future patches/config additively after upstream patches.
- Keep feature-branch commits small, atomic, and separated by concern, and register new squashable branches in `docs/argentum/rebasing.md`.

## Environment Rules

- Run all Python scripts, tests, linters, and tools through `uv` (`uv run ...`), never raw `python`, `python3`, or `pip`.
- Target the Ubuntu 24.04 Podman build container (`scripts/container.sh`) for consistent Linux builds.

## Base Version

- [`chromium_version.txt`](chromium_version.txt) — Target Chromium version.
- [`revision.txt`](revision.txt) — Upstream `ungoogled-chromium` revision.

## Architecture & Ownership

Query [docs/argentum/architecture.md](docs/argentum/architecture.md) for the full file-ownership boundary between Argentum and upstream paths and the layered build/runtime pipeline.

## Upstream Rebasing

Query [docs/argentum/rebasing.md](docs/argentum/rebasing.md) for the `master`/`main` branching model, registered squashable feature branches, syncing with upstream `ungoogled-chromium`, and resolving rebase conflicts.

## Validation & Contributing

Query [docs/argentum/contributing.md](docs/argentum/contributing.md) for local validation commands (`validate_config.py`, `check_all_code.sh`, `validate_patches.py`) and PR/branch conventions.

## Building

Query [docs/argentum/building.md](docs/argentum/building.md) for the automated 8-stage Linux build pipeline, GN configs, and AppImage packaging.

## Build Environment

Query [docs/argentum/environment.md](docs/argentum/environment.md) for `uv` usage, the Podman Ubuntu 24.04 build container (`Containerfile`, `scripts/container.sh`), and AppImage packaging (`scripts/package_appimage.py`).

## Bundled MCP Server

Query [docs/argentum/mcp.md](docs/argentum/mcp.md) for the pure-Go MCP server, C++ `ControlBridge`, CLI flags, on-demand Viz/Audio streaming, and E2E verification.

## Project Configs

Query [docs/argentum/configs.md](docs/argentum/configs.md) for the per-project `argentum.json`/`argentum.yaml` settings, how the file is found, and its security rules.

## Stealth & Fingerprint Masking

Query [docs/argentum/stealth.md](docs/argentum/stealth.md) for the `ARGENTUM_CONFIG` contract, Go launcher profile/GeoIP flags, and mock detection TDD workflow.

## Foreground Tabs & Focus Isolation

Query [docs/argentum/foreground-tabs.md](docs/argentum/foreground-tabs.md) for always-foreground tab patches, OS focus-stealing prevention, and operational trade-offs.

## Branding

Query [docs/argentum/branding.md](docs/argentum/branding.md) for logo assets (`assets/branding/`), palette, and `scripts/apply_branding.py`.

## Documentation Rules

- Update the docs in the same change as the behavior they describe, on the same feature branch: the owning file in `docs/argentum/`, and `README.md` for anything users would look for there. A change is not done while a doc still describes the old behavior.
- Treat what the MCP server tells agents (server instructions, tool and parameter descriptions) as documentation: describe every parameter, and state only what the code does.
- Document what a feature does and how to use it. Only give reasons that the maintainer stated.

## Markdown & Skill Authoring

Query [.agents/skills/skills-framework/SKILL.md](.agents/skills/skills-framework/SKILL.md) for the entity model and directives governing markdown files in this repository.
