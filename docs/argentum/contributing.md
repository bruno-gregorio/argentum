# Contributing to Argentum

Contributions to Argentum should preserve clean upstream rebases while building out Argentum's own features and documentation.

## Branching Workflow

- **`master` tracks upstream**: Keep `master` clean and fast-forwardable from upstream `ungoogled-chromium`. Never commit Argentum work directly to `master`.
- **Work in branches**: Always create topic or feature branches off `master` (or the active Argentum integration branch) and submit changes via Pull Requests.

## Rebase-First Guidelines

- Respect the ownership boundaries documented in [Architecture & Layering](architecture.md).
- Prefer **additive** files and patches (for example, documentation in `docs/argentum/`) over editing upstream files.
- Keep commits small, atomic, and scoped to a single concern (documentation, branding, configuration, or patches).
- Leave upstream `docs/*.md`, `.github/`, [`CODEOWNERS`](../../CODEOWNERS), and [`LICENSE`](../../LICENSE) untouched unless a change is strictly necessary.

## Local Checks Before Opening a PR

Run the checks relevant to the files you modified:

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

For maintaining GNU Quilt patches across Chromium version updates, see the upstream workflow in [Upstream Developing & Quilt Workflow](../developing.md).
