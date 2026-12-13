# Architecture & Layering

Argentum layers downstream changes onto [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium) by separating owned paths from upstream paths to keep `git rebase` clean.

## Ownership Boundaries

- **Argentum-owned additive paths** (zero upstream conflicts): [`AGENTS.md`](../../AGENTS.md), [`.agents/`](../../.agents/), [`argentum/`](../../argentum/), [`assets/branding/`](../../assets/branding/), [`scripts/`](../../scripts/), [`pyproject.toml`](../../pyproject.toml), [`uv.lock`](../../uv.lock), [`Containerfile`](../../Containerfile), [`.containerignore`](../../.containerignore), `docs/argentum/`, and future Argentum-specific patches or config in dedicated additive directories. Edit freely.
- **Intentional overrides** (minimal, predictable conflicts): [`README.md`](../../README.md), [`SUPPORT.md`](../../SUPPORT.md), [`.gitignore`](../../.gitignore) (`/.venv` entry), [`CODEOWNERS`](../../CODEOWNERS), and `.github/`. Keep concise; resolve rebase conflicts in favor of Argentum.
- **Intentionally removed upstream files**: `shell.nix`, `.requirements.txt`, and upstream `.github/` workflows/templates replaced by `uv` and Argentum CI. Keep deleted during rebases.
- **Upstream-owned paths** (keep untouched): `docs/*.md`, `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`, `utils/`, `devutils/`, [`pruning.list`](../../pruning.list), [`domain_substitution.list`](../../domain_substitution.list), [`domain_regex.list`](../../domain_regex.list), [`downloads.ini`](../../downloads.ini), [`chromium_version.txt`](../../chromium_version.txt), [`revision.txt`](../../revision.txt), and [`LICENSE`](../../LICENSE). Leave unmodified unless explicitly required.

## Rebase Conflict Resolution

Query [rebasing.md](rebasing.md) for the `master`/`main` branching model, syncing with upstream, and resolving conflicts on intentional root overrides.

## Inherited Build & Patch Pipeline

Argentum uses `ungoogled-chromium`'s binary pruning, GNU Quilt patch series ([`patches/series`](../../patches/series)), domain substitution, and GN/Ninja pipeline unchanged. Query [Upstream Design](../design.md) for config schemas, source file processors, and patch category definitions.
