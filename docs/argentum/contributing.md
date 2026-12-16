# Contributing to Argentum

Guidelines and validation checks for submitting changes to Argentum while preserving clean upstream rebases.

## Rules

- Keep `master` untouched; work on a feature branch off `main` and squash-merge into `main` via Pull Requests (one squashed commit per registered feature branch).
- Follow the file ownership boundaries in [architecture.md](architecture.md); prefer additive files and patches over editing upstream files.
- Keep feature-branch commits small, atomic, and separated by concern, and register new squashable branches in [rebasing.md](rebasing.md).

## Local Validation Checks

- **Squash-stack, branch parity, and offline patch-series checks**:

  ```sh
  uv run ./scripts/check_squash_stack.py
  ```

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

Query [rebasing.md](rebasing.md) for the `master`/`main` branching model, registered squashable feature branches, syncing with upstream, and rebasing `main`.
