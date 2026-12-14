#!/usr/bin/env -S uv run python
"""Resumable macOS Chromium build and signed/notarized .dmg packaging pipeline."""

import argparse
import os
import platform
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


def default_arch() -> str:
    machine = platform.machine().lower()
    if machine in ("arm64", "aarch64"):
        return "arm64"
    return "x64"


def setup_toolchain(src_dir: Path, env: dict[str, str]) -> None:
    stamp = src_dir / ".toolchain.stamp"
    if stamp.is_file():
        print("[stage 7/8] macOS LLVM/Rust toolchain already set up.")
        return

    print("[stage 7/8] Fetching Chromium LLVM/Rust toolchains for macOS...")
    fix_tool_downloading(src_dir)
    run_cmd(["uv", "run", src_dir / "tools" / "rust" / "update_rust.py"], cwd=src_dir, env=env)
    run_cmd(["uv", "run", src_dir / "tools" / "clang" / "scripts" / "update.py"], cwd=src_dir, env=env)
    stamp.touch()


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--jobs", type=int, default=4, help="Parallel build jobs for ninja/gn (default: 4)")
    parser.add_argument("--load-limit", type=float, default=None, help="Ninja load average limit -l")
    parser.add_argument("--arch", choices=("arm64", "x64"), default=default_arch(), help="Target macOS CPU architecture")
    parser.add_argument("--official", action="store_true", help="Enable official build + ThinLTO flags")
    parser.add_argument("--gn-only", action="store_true", help="Stop after gn gen without running ninja")
    parser.add_argument("--skip-package", action="store_true", help="Skip .app/.dmg packaging after ninja")
    parser.add_argument("--with-chromedriver", action="store_true", help="Also build chromedriver target")
    parser.add_argument("--no-low-priority", action="store_true", help="Disable nice CPU throttling")
    parser.add_argument("--sign-identity", default="", help="Developer ID Application signing identity")
    parser.add_argument("--notarize", action="store_true", help="Notarize and staple the output .dmg")
    parser.add_argument("--notary-profile", default="", help="Optional notarytool keychain profile")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    root = repo_root()
    build_dir = root / "build"
    dl_cache = build_dir / "download_cache"
    src_dir = build_dir / "src"
    out_dir = src_dir / "out" / "Default"
    load_limit = args.load_limit if args.load_limit is not None else float(args.jobs)
    low_priority = not args.no_low_priority
    env = os.environ.copy()

    fetch_sources(root, src_dir, dl_cache, with_crubit=False)
    apply_patches(root, src_dir, "macos")
    apply_domsub(root, src_dir)
    apply_branding(root, src_dir)
    write_combined_gn_args(
        root,
        out_dir,
        "macos",
        args.official,
        [f'target_cpu="{args.arch}"', f'v8_target_cpu="{args.arch}"'],
    )
    setup_toolchain(src_dir, env)
    bootstrap_and_run_gn(src_dir, out_dir, env, args.jobs, low_priority)

    if args.gn_only:
        return 0

    run_ninja(src_dir, env, args.jobs, load_limit, args.with_chromedriver, low_priority)

    if not args.skip_package:
        print("[package] Creating Argentum macOS .dmg...")
        pkg_cmd: list[str | Path] = [
            "uv",
            "run",
            root / "scripts" / "package_macos.py",
            "--build-dir",
            out_dir,
            "--arch",
            args.arch,
        ]
        if args.sign_identity:
            pkg_cmd.extend(["--sign-identity", args.sign_identity])
        if args.notarize:
            pkg_cmd.append("--notarize")
        if args.notary_profile:
            pkg_cmd.extend(["--notary-profile", args.notary_profile])
        run_cmd(pkg_cmd, cwd=root)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
