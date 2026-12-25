#!/usr/bin/env -S uv run python
"""Package an unpacked Chromium build directory (out/Default) into an Argentum AppImage."""

import argparse
import os
import shutil
import stat
import subprocess
import sys
import tempfile
from pathlib import Path

from apply_branding import detect_rasterizer, rasterize_png

HICOLOR_SIZES = (16, 24, 32, 48, 64, 128, 256, 512)

NAMED_RUNTIME_FILES = (
    "chrome",
    "chrome_sandbox",
    "chrome_crashpad_handler",
    "xdg-mime",
    "xdg-settings",
    "icudtl.dat",
    "vk_swiftshader_icd.json",
    "v8_context_snapshot.bin",
    "snapshot_blob.bin",
    "product_logo_48.png",
)

RUNTIME_GLOBS = ("*.pak", "*.bin", "*.so", "*.so.*")
RUNTIME_DIRS = ("locales", "MEIPreload", "WidevineCdm", "resources", "swiftshader")

DESKTOP_ENTRY = """[Desktop Entry]
Version=1.0
Name=Argentum
GenericName=Web Browser
Comment=Privacy-focused Chromium-based web browser
Exec=argentum %U
Icon=argentum
Terminal=false
Type=Application
Categories=Network;WebBrowser;
MimeType=text/html;text/xml;application/xhtml+xml;x-scheme-handler/http;x-scheme-handler/https;x-scheme-handler/ftp;application/pdf;
StartupNotify=true
StartupWMClass=argentum
"""

APPRUN_SCRIPT = """#!/bin/sh
set -eu
HERE="$(dirname "$(readlink -f "$0")")"
export APPDIR="$HERE"
exec "$HERE/usr/bin/argentum" "$@"
"""

GOARCH_MAP = {
    "x86_64": "amd64",
    "aarch64": "arm64",
}


def repo_root() -> Path:
    return Path(__file__).resolve().parent.parent


def read_version_string(root: Path) -> str:
    chromium_ver = (root / "chromium_version.txt").read_text(encoding="utf-8").strip()
    revision = (root / "revision.txt").read_text(encoding="utf-8").strip()
    return f"{chromium_ver}-{revision}"


def make_executable(path: Path) -> None:
    mode = path.stat().st_mode
    path.chmod(mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def copy_entry(src: Path, dst: Path) -> None:
    if src.is_symlink():
        if dst.exists() or dst.is_symlink():
            dst.unlink()
        dst.symlink_to(os.readlink(src))
    elif src.is_dir():
        shutil.copytree(src, dst, symlinks=True, dirs_exist_ok=True)
    else:
        shutil.copy2(src, dst)


def stage_runtime(build_dir: Path, lib_dir: Path) -> None:
    lib_dir.mkdir(parents=True, exist_ok=True)
    copied: set[str] = set()

    for name in NAMED_RUNTIME_FILES:
        src = build_dir / name
        if src.exists() or src.is_symlink():
            copy_entry(src, lib_dir / name)
            copied.add(name)

    for pattern in RUNTIME_GLOBS:
        for src in sorted(build_dir.glob(pattern)):
            if src.name in copied or src.is_dir():
                continue
            copy_entry(src, lib_dir / src.name)
            copied.add(src.name)

    for dirname in RUNTIME_DIRS:
        src = build_dir / dirname
        if src.is_dir():
            copy_entry(src, lib_dir / dirname)


def stage_icons(appdir: Path, svg_path: Path) -> None:
    backend = detect_rasterizer()

    shutil.copy2(svg_path, appdir / "argentum.svg")
    scalable = appdir / "usr" / "share" / "icons" / "hicolor" / "scalable" / "apps" / "argentum.svg"
    scalable.parent.mkdir(parents=True, exist_ok=True)
    shutil.copy2(svg_path, scalable)

    for size in HICOLOR_SIZES:
        icon_out = (
            appdir
            / "usr"
            / "share"
            / "icons"
            / "hicolor"
            / f"{size}x{size}"
            / "apps"
            / "argentum.png"
        )
        rasterize_png(backend, svg_path, size, size, icon_out)

    top_png = appdir / "argentum.png"
    shutil.copy2(
        appdir / "usr" / "share" / "icons" / "hicolor" / "256x256" / "apps" / "argentum.png",
        top_png,
    )
    dir_icon = appdir / ".DirIcon"
    if dir_icon.exists() or dir_icon.is_symlink():
        dir_icon.unlink()
    dir_icon.symlink_to("argentum.png")


def build_go_launcher(root: Path, output_bin: Path, arch: str) -> None:
    go_bin = shutil.which("go")
    if not go_bin:
        raise RuntimeError(
            "'go' toolchain not found on PATH. Run inside the build container ('./scripts/container.sh appimage')."
        )
    goarch = GOARCH_MAP.get(arch)
    if not goarch:
        raise RuntimeError(f"Unsupported architecture for Go launcher: {arch}")

    go_dir = root / "argentum" / "go"
    if not (go_dir / "go.mod").is_file():
        raise RuntimeError(f"Go module not found at {go_dir}")

    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env["GOOS"] = "linux"
    env["GOARCH"] = goarch

    output_bin.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run(
        [
            go_bin,
            "build",
            "-trimpath",
            "-ldflags=-s -w",
            "-o",
            str(output_bin),
            "./cmd/argentum",
        ],
        cwd=go_dir,
        env=env,
        check=True,
    )
    make_executable(output_bin)


def stage_appdir(
    appdir: Path,
    build_dir: Path,
    svg_path: Path,
    root: Path,
    arch: str,
    launcher_bin: Path | None = None,
) -> None:
    if appdir.exists():
        shutil.rmtree(appdir)
    appdir.mkdir(parents=True, exist_ok=True)

    stage_runtime(build_dir, appdir / "usr" / "lib" / "argentum")

    bin_dir = appdir / "usr" / "bin"
    bin_dir.mkdir(parents=True, exist_ok=True)
    dst_launcher = bin_dir / "argentum"
    if launcher_bin is not None:
        shutil.copy2(launcher_bin, dst_launcher)
        make_executable(dst_launcher)
    else:
        build_go_launcher(root, dst_launcher, arch)

    apprun_path = appdir / "AppRun"
    apprun_path.write_text(APPRUN_SCRIPT, encoding="utf-8")
    make_executable(apprun_path)

    desktop_root = appdir / "argentum.desktop"
    desktop_root.write_text(DESKTOP_ENTRY, encoding="utf-8")
    desktop_apps = appdir / "usr" / "share" / "applications" / "argentum.desktop"
    desktop_apps.parent.mkdir(parents=True, exist_ok=True)
    desktop_apps.write_text(DESKTOP_ENTRY, encoding="utf-8")

    stage_icons(appdir, svg_path)

    if shutil.which("desktop-file-validate"):
        subprocess.run(["desktop-file-validate", str(desktop_root)], check=True)


def run_appimagetool(
    appdir: Path,
    output_path: Path,
    arch: str,
    runtime_file: Path | None = None,
    gpg_key: str | None = None,
) -> None:
    appimagetool = shutil.which("appimagetool")
    if not appimagetool:
        raise RuntimeError(
            "'appimagetool' not found on PATH. Run inside the build container ('./scripts/container.sh appimage')."
        )

    output_path.parent.mkdir(parents=True, exist_ok=True)
    env = os.environ.copy()
    env["ARCH"] = arch
    env["APPIMAGE_EXTRACT_AND_RUN"] = "1"

    cmd = [appimagetool, "--no-appstream"]
    selected_runtime = runtime_file
    if selected_runtime is None:
        baked = Path(f"/opt/appimagetool/runtime-{arch}")
        if baked.is_file():
            selected_runtime = baked
    if selected_runtime is not None:
        cmd.extend(["--runtime-file", str(selected_runtime)])
    if gpg_key:
        cmd.extend(["-s", "--sign-key", gpg_key])
    cmd.extend([str(appdir), str(output_path)])

    subprocess.run(cmd, env=env, check=True)
    make_executable(output_path)


def parse_args() -> argparse.Namespace:
    root = repo_root()

    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--build-dir",
        type=Path,
        default=root / "build" / "src" / "out" / "Default",
        help="Chromium Ninja output directory (default: build/src/out/Default)",
    )
    parser.add_argument(
        "--output",
        type=Path,
        default=None,
        help="Output .AppImage file path (default: build/dist/Argentum-<version>-<revision>-<arch>.AppImage)",
    )
    parser.add_argument(
        "--svg",
        type=Path,
        default=root / "assets" / "branding" / "argentum-logo.svg",
        help="Source SVG logo (default: assets/branding/argentum-logo.svg)",
    )
    parser.add_argument(
        "--arch",
        default="x86_64",
        help="Target AppImage architecture (default: x86_64)",
    )
    parser.add_argument(
        "--runtime-file",
        type=Path,
        default=None,
        help="Optional pre-downloaded AppImage runtime binary (defaults to /opt/appimagetool/runtime-<arch> if present)",
    )
    parser.add_argument(
        "--work-dir",
        type=Path,
        help="Optional directory in which to stage AppDir",
    )
    parser.add_argument(
        "--keep-appdir",
        action="store_true",
        help="Preserve staged AppDir when --work-dir is provided",
    )
    parser.add_argument(
        "--gpg-key",
        default=None,
        help="Optional GPG key ID/fingerprint used by appimagetool (-s --sign-key)",
    )
    parser.add_argument(
        "--launcher-bin",
        type=Path,
        default=None,
        help="Optional prebuilt Go launcher binary to install at usr/bin/argentum",
    )
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    root = repo_root()
    build_dir = args.build_dir.resolve()
    svg_path = args.svg.resolve()
    default_out = root / "build" / "dist" / f"Argentum-{read_version_string(root)}-{args.arch}.AppImage"
    output_path = (args.output or default_out).resolve()

    chrome_bin = build_dir / "chrome"
    if not chrome_bin.is_file():
        print(f"error: Chromium binary not found: {chrome_bin}", file=sys.stderr)
        return 1
    if not svg_path.is_file():
        print(f"error: SVG logo not found: {svg_path}", file=sys.stderr)
        return 1

    runtime_file = args.runtime_file.resolve() if args.runtime_file else None
    launcher_bin = args.launcher_bin.resolve() if args.launcher_bin else None
    if args.work_dir:
        work_dir = args.work_dir.resolve()
        work_dir.mkdir(parents=True, exist_ok=True)
        appdir = work_dir / "Argentum.AppDir"
        stage_appdir(appdir, build_dir, svg_path, root, args.arch, launcher_bin)
        run_appimagetool(appdir, output_path, args.arch, runtime_file, args.gpg_key)
        if not args.keep_appdir:
            shutil.rmtree(appdir, ignore_errors=True)
    else:
        with tempfile.TemporaryDirectory(prefix="argentum-appdir-") as tmpdir:
            appdir = Path(tmpdir) / "Argentum.AppDir"
            stage_appdir(appdir, build_dir, svg_path, root, args.arch, launcher_bin)
            run_appimagetool(appdir, output_path, args.arch, runtime_file, args.gpg_key)

    size_mb = output_path.stat().st_size / (1024 * 1024)
    print(f"created {output_path} ({size_mb:.2f} MiB)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
