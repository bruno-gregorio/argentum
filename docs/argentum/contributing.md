# Contributing to Argentum

Guidelines and validation checks for submitting changes to Argentum while preserving clean upstream rebases.

## Rules

- Never commit, merge, or cherry-pick directly onto `master` or `main`, and never bypass `.githooks/` with `--no-verify`.
- Develop on the owning registered feature branch (or register a new branch at the end of **Squashable Branches (Squash Order)** in [rebasing.md](rebasing.md)) and regenerate `main` exclusively via `scripts/rebuild_main_squash.py`.
- Follow the file ownership boundaries in [architecture.md](architecture.md); prefer additive files and patches over editing upstream files.
- Keep feature-branch commits small, atomic, and separated by concern.
- Update the docs in the same change as the behavior they describe, following the **Documentation Rules** in [AGENTS.md](../../AGENTS.md).

## Git Hooks & Branch Workflow

1. **Enable tracked Git hooks (one-time per clone)**:

   ```sh
   uv run ./scripts/install_git_hooks.py
   ```

2. **Commit atomic changes on the owning feature branch** (`.githooks/pre-commit` blocks direct `main`/`master` commits, cross-branch merge conflicts, and Chromium patch conflicts):

   ```sh
   git checkout <registered-branch>
   git commit
   ```

3. **Restack downstream branches and regenerate `main`**:

   ```sh
   uv run ./scripts/rebuild_main_squash.py --restack
   ```

## Local Validation Checks

- **Squash-stack, branch parity, and offline/pristine Chromium patch-series checks**:

  ```sh
  uv run ./scripts/check_squash_stack.py
  uv run ./scripts/check_squash_stack.py --warm-patch-cache
  ```

- **Config, `flags.gn`, `downloads.ini`, or `patches/` changes**:

  ```sh
  uv run ./devutils/validate_config.py
  ```

- **Python changes in `utils/` or `devutils/`**:

  ```sh
  uv run ./devutils/check_all_code.sh
  ```

- **Changes to branding, build, packaging, or squash-stack scripts in `scripts/`**:

  ```sh
  uv run pytest -p no:cacheprovider scripts
  ```

- **Patch changes against an unpacked Chromium tree at `build/src`**:

  ```sh
  uv run ./devutils/validate_patches.py -l build/src
  ```

## Patch Maintenance Workflow

Query [Upstream Developing & Quilt Workflow](../developing.md) for refreshing GNU Quilt patches across Chromium version updates.

## Upstream Rebasing

Query [rebasing.md](rebasing.md) for the `master`/`main` branching model, registered squashable feature branches, syncing with upstream, and rebasing `main`.
