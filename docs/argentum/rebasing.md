# Upstream Sync & Rebasing

Branching model, squashable feature branch registry, and procedures for syncing `master` with upstream `ungoogled-chromium` and maintaining `main`.

## Branch Model

- **`master`**: Strict fast-forward mirror of `upstream/master` (`ungoogled-chromium`). Never receives Argentum commits.
- **`main`**: Strict base on `master`. Every commit above `master` is a single squashed commit representing one registered squashable feature branch, applied in **Squashable Branches (Squash Order)** sequence.
- **Squashable feature branches**: Topic branches where changes are developed as small, atomic commits, stacked in squash order (each branch rebased onto the preceding branch) and squashed onto `main` (1:1 mapping with commits on `main`).

## Squashable Branches (Squash Order)

1. **Branding (`docs/rebrand-argentum`)**: All Argentum branding (logo, icon generation, product strings, metadata, Linux profile naming in `assets/branding/` and `scripts/apply_branding.py`) and repository documentation (`README.md`, `SUPPORT.md`, `AGENTS.md`, `docs/argentum/`, `.agents/skills/`).
2. **Build (`feat/build-environment`)**: All build setup and CI changes — standardized `uv` Python environment (`pyproject.toml`, `uv.lock`), Ubuntu 24.04 Podman container (`Containerfile`, `.containerignore`, `scripts/container.sh`), Linux Chromium build pipeline, additive Linux patches and GN flags (`scripts/build_linux.py`, `argentum/config/`, `argentum/patches/`), AppImage packaging (`scripts/package_appimage.py`), modernized GitHub Actions workflows and `CODEOWNERS` (`.github/`, removal of `shell.nix` and `.requirements.txt`).
3. **Stealth (`feat/stealth`)**: C++ anti-detection patches (`argentum/patches/stealth/`), Go stealth launcher/GeoIP/profile module and TDD mock detection E2E suite (`argentum/go/`), and stealth documentation (`docs/argentum/stealth.md`).
4. **Foreground Tabs (`feat/foreground-tabs`)**: C++ patches keeping all tabs visible, focused, unthrottled, undiscarded, and preventing OS window focus stealing (`argentum/patches/foreground-tabs/`), foreground-tab TDD mock page and E2E suite (`argentum/go/`), and documentation (`docs/argentum/foreground-tabs.md`).

## Rules

- Never commit Argentum changes to `master`; keep `master` strictly fast-forwardable from `upstream/master`.
- Keep `main` strictly based on `master` with exactly one squashed commit per registered feature branch, squashed in **Squashable Branches (Squash Order)** sequence (`1.` → `2.` → ...).
- Rebase each dependent feature branch onto the preceding squashable branch so the stack matches the squash order.
- Develop work on feature branches in small, atomic, additive commits to minimize conflict surface.
- Update **Squashable Branches (Squash Order)** whenever a squashable feature branch is added, renamed, or retired.
- Consult the conflicting branch's documented intent in **Squashable Branches (Squash Order)** when resolving rebase or merge conflicts so each layer's goal is preserved instead of blindly picking one side.

## Integrating a Feature Branch into main

1. **Rebase the feature branch onto the preceding branch (or `main`)**:

   ```sh
   git checkout <branch>
   git rebase <preceding-branch-or-main>
   ```

2. **Squash-merge the feature branch into `main`**:

   ```sh
   git checkout main
   git merge --squash <branch>
   git commit
   ```

3. **Fold follow-up updates into the branch's existing `main` commit (if already present)**: If `<branch>` already has a squashed commit on `main`, fold the new squashed commit into it with `git rebase -i master` (`squash` or `fixup`) so `main` retains one commit per registered branch.

4. **Run validation**: Execute the local checks listed in [contributing.md](contributing.md), or restack and rebuild `main` deterministically:

   ```sh
   uv run ./scripts/rebuild_main_squash.py --restack
   ```

## Syncing Upstream & Rebasing main

1. **Automated sync, cascade rebase, and `main` rebuild (recommended)**: Dry-run first against `upstream/master`, then execute the fast-forward, stacked branch rebase, `main` squash rebuild, and post-rebase validation:

   ```sh
   uv run ./scripts/rebase_upstream.py --dry-run
   uv run ./scripts/rebase_upstream.py
   ```

2. **Publish the rebased stack atomically**:

   ```sh
   git push --atomic --force-with-lease origin master main docs/rebrand-argentum feat/build-environment feat/stealth feat/foreground-tabs feat/mcp-server docs/project-docs
   ```

3. **Manual fallback**: Configure `upstream` (`https://github.com/ungoogled-software/ungoogled-chromium.git`), fast-forward `master` (`git merge --ff-only upstream/master`), rebase each branch in squash order, rebuild `main` with `uv run ./scripts/rebuild_main_squash.py --restack`, and run `uv run ./scripts/check_squash_stack.py`.

## Exceptions

- **Conflicts in `README.md` or `SUPPORT.md`**: During `git rebase master`, `--ours` is upstream (`master`) and `--theirs` is the Argentum commit being replayed. Inspect upstream's diff (`git diff :1:README.md :2:README.md`) for relevant updates, then keep Argentum's version and continue (repeat for `SUPPORT.md` if conflicted):

  ```sh
  git checkout --theirs README.md
  git add README.md
  git rebase --continue
  ```

- **Rebuilding `main` from scratch**: Reset `main` to `master` and squash-merge each registered branch in **Squashable Branches (Squash Order)** sequence using:

  ```sh
  uv run ./scripts/rebuild_main_squash.py --restack
  ```

- **Patch conflicts after a Chromium bump**: Refresh any conflicting Argentum patches using the GNU Quilt workflow in [Upstream Developing & Quilt Workflow](../developing.md).

## Validation Commands

- **Squash-stack, conflict-marker, and patch-series checks**: Verify linear branch stacking, dry-run squash, `main` tree parity, and offline inter-patch stacking:

  ```sh
  uv run ./scripts/check_squash_stack.py
  ```

- **Upstream config and patch checks**: Query [contributing.md](contributing.md) for the config, Python, and Chromium source-tree validation commands to run after rebasing.
