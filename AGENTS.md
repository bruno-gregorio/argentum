# AGENTS.md

Instructions for coding agents working in the **Argentum** repository.

## Project Overview

Argentum is a custom Chromium-based browser built as a downstream layer on top of [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium).

- Base Chromium version: [`chromium_version.txt`](chromium_version.txt)
- Upstream `ungoogled-chromium` revision: [`revision.txt`](revision.txt)

## Rebase-First Rules

Keeping upstream rebases simple is a core invariant of this repository:

1. **Never commit to `master`**: `master` mirrors upstream `ungoogled-chromium`. Always work on a topic or feature branch.
2. **Keep diffs minimal and additive**: Prefer adding new files/directories over modifying upstream-owned files.
3. **Do not modify upstream files unless explicitly requested**:
   - Leave `docs/*.md`, `.github/`, `CODEOWNERS`, `LICENSE`, `utils/`, `devutils/`, `patches/core/`, `patches/extra/`, and `patches/upstream-fixes/` untouched.
   - Only `README.md` and `SUPPORT.md` intentionally override upstream root files.
4. **Place Argentum docs in `docs/argentum/`**: See [`docs/argentum/architecture.md`](docs/argentum/architecture.md) for the full ownership boundary and [`docs/argentum/rebasing.md`](docs/argentum/rebasing.md) for the rebase workflow.
5. **Layer future patches and config additively**: Add Argentum-specific patches/configurations in dedicated additive paths applied after upstream patches rather than mutating upstream patches in place.

## Repository Map

- `docs/argentum/` — Argentum-owned documentation (`architecture.md`, `rebasing.md`, `building.md`, `contributing.md`)
- `docs/` (`*.md`) — Inherited upstream `ungoogled-chromium` documentation (reference only)
- `patches/` — GNU Quilt patch series (`patches/series`, `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`)
- `utils/` — Source download, binary pruning, patch application, and domain substitution scripts
- `devutils/` — Validation, linting, formatting, and list/patch maintenance utilities
- `flags.gn` — Shared baseline GN build flags
- `chromium_version.txt`, `revision.txt` — Upstream Chromium target version and revision

## Validation Commands

Run the appropriate checks after making changes:

- Validate patches, `patches/series`, `flags.gn`, and `downloads.ini`:
  ```sh
  ./devutils/validate_config.py
  ```
- Format, lint, and test Python tooling (`utils/` and `devutils/`):
  ```sh
  ./devutils/check_all_code.sh
  ```
- Validate patch application against an unpacked Chromium tree at `build/src`:
  ```sh
  ./devutils/validate_patches.py -l build/src
  ```

## Commit Hygiene

- Keep commits small, atomic, and separated by concern (documentation, branding, configuration, patches).
- Write clear commit messages so commits remain easy to inspect, reorder, or drop during future rebases onto `master`.
