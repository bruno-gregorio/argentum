# Architecture & Layering

Argentum layers downstream changes onto [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium) by separating owned paths from upstream paths to keep `git rebase` clean.

## Ownership Boundaries

- **Argentum-owned additive paths** (zero upstream conflicts): [`AGENTS.md`](../../AGENTS.md), [`.agents/`](../../.agents/), [`.githooks/`](../../.githooks/), [`argentum/`](../../argentum/), [`assets/branding/`](../../assets/branding/), [`scripts/`](../../scripts/), [`pyproject.toml`](../../pyproject.toml), [`uv.lock`](../../uv.lock), [`Containerfile`](../../Containerfile), [`.containerignore`](../../.containerignore), `docs/argentum/`, and future Argentum-specific patches or config in dedicated additive directories. Edit freely.
- **Intentional overrides** (minimal, predictable conflicts): [`README.md`](../../README.md), [`SUPPORT.md`](../../SUPPORT.md), [`.gitignore`](../../.gitignore) (`/.venv` entry), [`CODEOWNERS`](../../CODEOWNERS), and `.github/`. Keep concise; resolve rebase conflicts in favor of Argentum.
- **Intentionally removed upstream files**: `shell.nix`, `.requirements.txt`, and upstream `.github/` workflows/templates replaced by `uv` and Argentum CI. Keep deleted during rebases.
- **Upstream-owned paths** (keep untouched): `docs/*.md`, `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`, `utils/`, `devutils/`, [`pruning.list`](../../pruning.list), [`domain_substitution.list`](../../domain_substitution.list), [`domain_regex.list`](../../domain_regex.list), [`downloads.ini`](../../downloads.ini), [`chromium_version.txt`](../../chromium_version.txt), [`revision.txt`](../../revision.txt), and [`LICENSE`](../../LICENSE). Leave unmodified unless explicitly required.

## Rebase Conflict Resolution

Query [rebasing.md](rebasing.md) for the `master`/`main` branching model, syncing with upstream, and resolving conflicts on intentional root overrides.

## Layered Build, Patch & Runtime Pipeline

1. **Upstream `ungoogled-chromium` foundation**: Applies binary pruning ([`pruning.list`](../../pruning.list)), upstream GNU Quilt patches ([`patches/series`](../../patches/series)), and domain substitution ([`domain_substitution.list`](../../domain_substitution.list), [`domain_regex.list`](../../domain_regex.list)). Query [Upstream Design](../design.md) for upstream config schemas and processor details.
2. **Argentum additive Chromium layer**: Applies [`argentum/patches/series`](../../argentum/patches/series) (`stealth/`, `foreground-tabs/`, `mcp/`) plus platform-specific `argentum/patches/{linux,macos,windows}/series` after upstream patches, merges shared and per-OS GN flags ([`argentum/config/`](../../argentum/config/)), and injects cross-platform Argentum branding via [`scripts/apply_branding.py`](../../scripts/apply_branding.py). Query [building.md](building.md) for the automated 8-stage pipeline.
3. **Static Go launcher & in-process C++ runtime**: Platform packagers ([`scripts/package_appimage.py`](../../scripts/package_appimage.py), [`scripts/package_macos.py`](../../scripts/package_macos.py), [`scripts/package_windows.py`](../../scripts/package_windows.py)) bundle the `CGO_ENABLED=0` Go binary ([`argentum/go/cmd/argentum/`](../../argentum/go/cmd/argentum/)) alongside Chromium, synthesizing `ARGENTUM_CONFIG`, launching the bundled MCP `2025-03-26` server, and bridging to Chromium via CDP pipes (`ARGENTUM_CDP_PIPE=1` on POSIX, `ARGENTUM_CDP_PIPE_HANDLES` on Windows) and the `ControlBridge` `AF_UNIX` socket (`ARGENTUM_CONTROL_SOCKET`). Query [stealth.md](stealth.md), [foreground-tabs.md](foreground-tabs.md), and [mcp.md](mcp.md) for subsystem details.
