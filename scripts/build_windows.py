#!/usr/bin/env -S uv run python
"""Resumable Windows Chromium build and portable/NSIS packaging pipeline."""

import argparse
import os
from pathlib import Path

from build_common import (
    apply_branding,
    apply_domsub,
    apply_patches,
    bootstrap_and_run_gn,
    fetch_sources,
    fix_tool_downloading,
    repo_root,
    run_cmd,
    run_ninja,
    write_combined_gn_args,
)


def setup_toolchain(src_dir: Path, env: dict[str, str]) -> None:
    stamp = src_dir / ".toolchain.stamp"
    if stamp.is_file():
        print("[stage 7/8] Windows LLVM/Rust toolchain already set up.")
        return

    print("[stage 7/8] Fetching Chromium LLVM/Rust toolchains for Windows...")
    fix_tool_downloading(src_dir)
    run_cmd(["uv", "run", src_dir / "tools" / "rust" / "update_rust.py"], cwd=src_dir, env=env)
    run_cmd(["uv", "run", src_dir / "tools" / "clang" / "scripts" / "update.py"], cwd=src_dir, env=env)
    stamp.touch()


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--jobs", type=int, default=4, help="Parallel build jobs for ninja/gn (default: 4)")
    parser.add_argument("--arch", choices=("x64", "arm64"), default="x64", help="Target Windows CPU architecture")
    parser.add_argument("--official", action="store_true", help="Enable official build + ThinLTO flags")
    parser.add_argument("--gn-only", action="store_true", help="Stop after gn gen without running ninja")
    parser.add_argument("--skip-package", action="store_true", help="Skip .zip/installer packaging after ninja")
    parser.add_argument("--with-chromedriver", action="store_true", help="Also build chromedriver target")
    parser.add_argument("--installer", action="store_true", help="Also build NSIS setup .exe via makensis")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    root = repo_root()
    build_dir = root / "build"
    dl_cache = build_dir / "download_cache"
    src_dir = build_dir / "src"
    out_dir = src_dir / "out" / "Default"
    env = os.environ.copy()
    env.setdefault("DEPOT_TOOLS_WIN_TOOLCHAIN", "0")

    fetch_sources(root, src_dir, dl_cache, with_crubit=False)
    apply_patches(root, src_dir, "windows")
    apply_domsub(root, src_dir)
    apply_branding(root, src_dir)
    write_combined_gn_args(
        root,
        out_dir,
        "windows",
        args.official,
        [f'target_cpu="{args.arch}"', f'v8_target_cpu="{args.arch}"'],
    )
    setup_toolchain(src_dir, env)
    bootstrap_and_run_gn(src_dir, out_dir, env, args.jobs, low_priority=False)

    if args.gn_only:
        return 0

    run_ninja(src_dir, env, args.jobs, None, args.with_chromedriver, low_priority=False)

    if not args.skip_package:
        print("[package] Creating Argentum Windows distribution...")
        pkg_cmd: list[str | Path] = [
            "uv",
            "run",
            root / "scripts" / "package_windows.py",
            "--build-dir",
            out_dir,
            "--arch",
            args.arch,
        ]
        if args.installer:
            pkg_cmd.append("--installer")
        run_cmd(pkg_cmd, cwd=root)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
