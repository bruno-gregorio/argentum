# Build Environment

Standardized Python (`uv`) and Ubuntu 24.04 Podman container configuration for reproducible Linux and AppImage builds.

## Rules

- Run all Python scripts, tests, linters, and validation commands through `uv` (`uv run ...`), never raw `python`, `python3`, or `pip`.
- Keep Python version and dependencies locked in [`pyproject.toml`](../../pyproject.toml) and [`uv.lock`](../../uv.lock) matching [`.python-version`](../../.python-version).
- Use the Ubuntu 24.04 [`Containerfile`](../../Containerfile) via [`scripts/container.sh`](../../scripts/container.sh) (Podman-first) for consistent Linux Chromium and AppImage builds across hosts.

## Files

- [`pyproject.toml`](../../pyproject.toml) and [`uv.lock`](../../uv.lock) — Locked Python 3.10 toolchain and dependencies for `utils/`, `devutils/`, and `scripts/`.
- [`Containerfile`](../../Containerfile) and [`.containerignore`](../../.containerignore) — Reproducible Ubuntu 24.04 image with Clang/LLVM, Ninja, Quilt, Chromium dev libraries, AppImage tools (`patchelf`, `squashfs-tools`, `fuse3`, `libfuse2t64`, pre-extracted `appimagetool` `1.9.1` at `/opt/appimagetool`), `uv`, and a pre-synced virtualenv at `/opt/argentum-venv`.
- [`scripts/container.sh`](../../scripts/container.sh) — Podman wrapper (`build`, `shell`, `run`, `appimage`) handling rootless `--userns=keep-id` and SELinux `:Z` bind-mount labels automatically.
- [`scripts/package_appimage.py`](../../scripts/package_appimage.py) — Packages an unpacked Chromium output directory into an Argentum `.AppImage`.

## Steps

1. **Sync the local host Python environment (when running commands outside the container)**:

   ```sh
   uv sync --frozen
   ```

2. **Build the Ubuntu 24.04 container image**:

   ```sh
   ./scripts/container.sh build
   ```

3. **Run commands inside the container**:

   ```sh
   ./scripts/container.sh run -- uv run ./devutils/validate_config.py
   ```

4. **Open an interactive build shell inside the container**:

   ```sh
   ./scripts/container.sh shell
   ```

5. **Package a built Chromium tree into an AppImage**:

   ```sh
   ./scripts/container.sh appimage
   ```

## Exceptions

- **Using Docker instead of Podman**: Set `CONTAINER_ENGINE=docker` when invoking [`scripts/container.sh`](../../scripts/container.sh):

  ```sh
  CONTAINER_ENGINE=docker ./scripts/container.sh build
  ```

- **Running `podman` directly without `scripts/container.sh`**: Pass `--userns=keep-id` and append `:Z` to the workspace mount on SELinux-enforcing hosts so container writes stay owned by your host user:

  ```sh
  podman run --rm -it --userns=keep-id -v "$PWD:/workspace:Z" -w /workspace -e HOME=/tmp localhost/argentum-build:ubuntu24.04
  ```

- **Updating Python dependencies**: Modify [`pyproject.toml`](../../pyproject.toml), run `uv lock`, and rebuild the container image with `./scripts/container.sh build`.

## Building & Validation

Query [building.md](building.md) for Chromium build stages and [contributing.md](contributing.md) for local validation commands.

