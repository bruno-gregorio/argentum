#!/usr/bin/env bash
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
CONTAINER_ENGINE="${CONTAINER_ENGINE:-podman}"
IMAGE_NAME="${ARGENTUM_IMAGE:-localhost/argentum-build:ubuntu24.04}"

usage() {
    cat <<'EOF'
Usage: scripts/container.sh <command> [args...]

Commands:
  build             Build the Ubuntu 24.04 build container image from Containerfile
  shell             Start an interactive bash shell in /workspace
  run [--] <cmd..>  Run a command inside the build container in /workspace
  build-browser     Run the full Linux Chromium + branding + AppImage build pipeline
  appimage [args]   Package build/src/out/Default into an Argentum AppImage

Environment variables:
  CONTAINER_ENGINE      Container CLI to use (default: podman; e.g. docker)
  ARGENTUM_IMAGE        Target image tag (default: localhost/argentum-build:ubuntu24.04)
  ARGENTUM_CPUS         Optional CPU quota limit (e.g. 4)
  ARGENTUM_MEMORY       Optional RAM limit (e.g. 14g)
  ARGENTUM_MEMORY_SWAP  Optional memory+swap limit (e.g. 22g)
  ARGENTUM_CPU_SHARES   Optional relative CPU weight (e.g. 128)
EOF
}

mount_spec() {
    local opts=""
    if command -v getenforce >/dev/null 2>&1 && [ "$(getenforce)" = "Enforcing" ]; then
        opts=":Z"
    fi
    printf "%s:/workspace%s" "$REPO_ROOT" "$opts"
}

run_container() {
    local interactive="$1"
    shift

    local engine_args=(run --rm)
    if [ "$interactive" = "1" ]; then
        engine_args+=(-it)
    fi

    if [ "$(basename "$CONTAINER_ENGINE")" = "podman" ]; then
        engine_args+=(--userns=keep-id)
    fi

    if [ -n "${ARGENTUM_CPUS:-}" ]; then
        engine_args+=(--cpus="$ARGENTUM_CPUS")
    fi
    if [ -n "${ARGENTUM_MEMORY:-}" ]; then
        engine_args+=(--memory="$ARGENTUM_MEMORY")
    fi
    if [ -n "${ARGENTUM_MEMORY_SWAP:-}" ]; then
        engine_args+=(--memory-swap="$ARGENTUM_MEMORY_SWAP")
    fi
    if [ -n "${ARGENTUM_CPU_SHARES:-}" ]; then
        engine_args+=(--cpu-shares="$ARGENTUM_CPU_SHARES")
    fi

    engine_args+=(
        -v "$(mount_spec)"
        -w /workspace
        -e HOME=/tmp
        -e UV_CACHE_DIR=/tmp/uv-cache
    )

    exec "$CONTAINER_ENGINE" "${engine_args[@]}" "$IMAGE_NAME" "$@"
}

if [ $# -lt 1 ]; then
    usage
    exit 1
fi

case "$1" in
    build)
        shift
        build_args=(build -f "$REPO_ROOT/Containerfile" -t "$IMAGE_NAME")
        if [ "$(basename "$CONTAINER_ENGINE")" = "podman" ]; then
            build_args+=(--format oci)
        fi
        exec "$CONTAINER_ENGINE" "${build_args[@]}" "$@" "$REPO_ROOT"
        ;;
    shell)
        shift
        if [ $# -gt 0 ]; then
            echo "error: 'shell' does not accept extra arguments; use 'run -- <cmd>'" >&2
            exit 1
        fi
        run_container 1 /bin/bash
        ;;
    run)
        shift
        if [ "${1:-}" = "--" ]; then
            shift
        fi
        if [ $# -lt 1 ]; then
            echo "error: 'run' requires a command" >&2
            exit 1
        fi
        run_container 0 "$@"
        ;;
    build-browser)
        shift
        run_container 0 uv run ./scripts/build_linux.py "$@"
        ;;
    appimage)
        shift
        run_container 0 uv run ./scripts/package_appimage.py "$@"
        ;;
    -h|--help|help)
        usage
        ;;
    *)
        echo "error: unknown command '$1'" >&2
        usage
        exit 1
        ;;
esac

