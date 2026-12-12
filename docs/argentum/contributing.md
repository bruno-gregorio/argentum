# Contributing to Argentum

Guidelines and validation checks for submitting changes to Argentum while preserving clean upstream rebases.

## Rules

- Keep `master` untouched; branch off `master` (or the active Argentum integration branch) and submit changes via Pull Requests.
- Follow the file ownership boundaries in [architecture.md](architecture.md); prefer additive files and patches over editing upstream files.
- Keep commits small, atomic, and separated by concern (documentation, branding, configuration, patches).

## Local Validation Checks

- **Config, `flags.gn`, `downloads.ini`, or `patches/` changes**:

  ```sh
  ./devutils/validate_config.py
  ```

- **Python changes in `utils/` or `devutils/`**:

  ```sh
  ./devutils/check_all_code.sh
  ```

- **Patch changes against an unpacked Chromium tree at `build/src`**:

  ```sh
  ./devutils/validate_patches.py -l build/src
  ```

## Patch Maintenance Workflow

Query [Upstream Developing & Quilt Workflow](../developing.md) for refreshing GNU Quilt patches across Chromium version updates.

## Upstream Rebasing

Query [rebasing.md](rebasing.md) for syncing `master` with upstream and rebasing Argentum branches.
