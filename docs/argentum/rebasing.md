# Upstream Sync & Rebasing

Branching model, squashable feature branch registry, and procedures for syncing `master` with upstream `ungoogled-chromium` and maintaining `main`.

## Branch Model

- **`master`**: Strict fast-forward mirror of `upstream/master` (`ungoogled-chromium`). Never receives Argentum commits.
- **`main`**: Strict base on `master`. Every commit above `master` is a single squashed commit representing one registered squashable feature branch, applied in **Squashable Branches (Squash Order)** sequence. `main` never accepts direct `git commit`, `git merge`, or `git cherry-pick` operations and is generated exclusively by `scripts/rebuild_main_squash.py` (guarded by `.githooks/`).
- **Squashable feature branches**: Topic branches where changes are developed as small, atomic commits, stacked in squash order (each branch rebased onto the preceding branch) and squashed onto `main` (1:1 mapping with commits on `main`).

## Squashable Branches (Squash Order)

1. **Branding (`docs/rebrand-argentum`)**: All Argentum branding (logo, icon generation, product strings, metadata, Linux profile naming in `assets/branding/` and `scripts/apply_branding.py`), repository documentation (`README.md`, `SUPPORT.md`, `AGENTS.md`, `docs/argentum/`, `.agents/skills/`), and Git workflow enforcement (tracked Git hooks and squash/patch verification scripts in `.githooks/` and `scripts/`, removal of the upstream GitHub workflows).
2. **Build (`feat/build-environment`)**: All build setup and CI changes — standardized `uv` Python environment (`pyproject.toml`, `uv.lock`), Ubuntu 24.04 Podman container (`Containerfile`, `.containerignore`, `scripts/container.sh`), Linux Chromium build pipeline, additive Linux patches and GN flags (`scripts/build_linux.py`, `argentum/config/`, `argentum/patches/`), AppImage packaging (`scripts/package_appimage.py`), modernized GitHub Actions workflows and `CODEOWNERS` (`.github/`, removal of `shell.nix` and `.requirements.txt`).
3. **Stealth (`feat/stealth`)**: C++ anti-detection patches (`argentum/patches/stealth/`), Go stealth launcher/GeoIP/profile module and TDD mock detection E2E suite (`argentum/go/`), and stealth documentation (`docs/argentum/stealth.md`).
4. **Foreground Tabs (`feat/foreground-tabs`)**: C++ patches keeping all tabs visible, focused, unthrottled, undiscarded, and preventing OS window focus stealing (`argentum/patches/foreground-tabs/`), foreground-tab TDD mock page and E2E suite (`argentum/go/`), and documentation (`docs/argentum/foreground-tabs.md`).
5. **Bundled MCP Server (`feat/mcp-server`)**: C++ `ControlBridge` (`ARGENTUM_CDP_PIPE=1`, `ARGENTUM_CONTROL_SOCKET`, Tab Groups, Pointer Lock, Viz WebM VP9/AV1, pre-mute `AudioLoopback`) under `argentum/patches/mcp/`, pure-Go MCP server/client, multi-agent isolation, game-grade input, and hermetic MCP E2E suites (`argentum/go/`), and documentation (`docs/argentum/mcp.md`).
6. **Project Documentation (`docs/project-docs`)**: Top-level README positioning, competitor comparisons, human-use trade-offs, build guide, and architecture/agent documentation sync (`README.md`, `AGENTS.md`, `docs/argentum/building.md`, `docs/argentum/architecture.md`, `docs/argentum/rebasing.md`).
7. **Project Configs (`feat/configs`)**: Per-project `argentum.json`/`argentum.yaml` files replacing launcher flags, with separate logins, spoofing, and headless screen per project (`argentum/go/internal/project/`, `argentum/go/cmd/argentum/project.go`), and documentation (`docs/argentum/configs.md`).

## Rules

- Never commit, merge, or cherry-pick directly onto `master` or `main` (never bypass `.githooks/` with `--no-verify`); keep `master` strictly fast-forwardable from `upstream/master` and regenerate `main` exclusively via `scripts/rebuild_main_squash.py`.
- Keep `main` strictly based on `master` with exactly one squashed commit per registered feature branch, squashed in **Squashable Branches (Squash Order)** sequence (`1.` → `2.` → ...).
- Rebase each dependent feature branch onto the preceding squashable branch so the stack matches the squash order.
- Develop work on feature branches in small, atomic, additive commits to minimize conflict surface.
- Update **Squashable Branches (Squash Order)** whenever a squashable feature branch is added, renamed, or retired.
- Consult the conflicting branch's documented intent in **Squashable Branches (Squash Order)** when resolving rebase or merge conflicts so each layer's goal is preserved instead of blindly picking one side.

## Integrating a Feature Branch into main

1. **Enable tracked Git hooks (one-time per clone)**:

   ```sh
   uv run ./scripts/install_git_hooks.py
   ```

2. **Commit atomic changes on the owning feature branch** (registering any new branch at the end of **Squashable Branches (Squash Order)**; `.githooks/pre-commit` blocks cross-branch merge conflicts and Chromium patch conflicts):

   ```sh
   git checkout <branch>
   git commit
   ```

3. **Restack downstream branches and regenerate `main`**:

   ```sh
   uv run ./scripts/rebuild_main_squash.py --restack
   ```

4. **Run validation**:

   ```sh
   uv run ./scripts/check_squash_stack.py
   ```

## Syncing Upstream & Rebasing main

1. **Automated sync, cascade rebase, and `main` rebuild (recommended)**: Dry-run first against `upstream/master`, then execute the fast-forward, stacked branch rebase, `main` squash rebuild, and post-rebase validation:

   ```sh
   uv run ./scripts/rebase_upstream.py --dry-run
   uv run ./scripts/rebase_upstream.py
   ```

2. **Publish the rebased stack atomically**:

   ```sh
   git push --atomic --force-with-lease origin master main docs/rebrand-argentum feat/build-environment feat/stealth feat/foreground-tabs feat/mcp-server docs/project-docs feat/configs
   ```

3. **Manual fallback**: Configure `upstream` (`https://github.com/ungoogled-software/ungoogled-chromium.git`), fast-forward `master` (`git merge --ff-only upstream/master`), rebase each branch in squash order, rebuild `main` with `uv run ./scripts/rebuild_main_squash.py --restack`, and run `uv run ./scripts/check_squash_stack.py`.

## Exceptions

- **Conflicts in Argentum overrides (`README.md`, `SUPPORT.md`, `CODEOWNERS`, `.github/`)**: During `git rebase master`, `--ours` is upstream (`master`) and `--theirs` is the Argentum commit being replayed. Inspect upstream's diff (`git diff :1:<file> :2:<file>`) for relevant updates, then keep Argentum's version and continue:

  ```sh
  git checkout --theirs <file>
  git add <file>
  git rebase --continue
  ```

- **Modify/delete conflicts on intentionally removed files (`shell.nix`, `.requirements.txt`, deleted upstream workflows)**: Keep the deletion and continue:

  ```sh
  git rm <file>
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
