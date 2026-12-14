#!/usr/bin/env -S uv run python
"""Shared helpers and resumable source/GN/Ninja stages for Argentum Chromium builds."""

from __future__ import annotations

import os
import re
import shutil
import subprocess
from pathlib import Path


def repo_root() -> Path:
    return Path(__file__).resolve().parent.parent


def read_version_string(root: Path) -> str:
    chromium_ver = (root / "chromium_version.txt").read_text(encoding="utf-8").strip()
    revision = (root / "revision.txt").read_text(encoding="utf-8").strip()
    return f"{chromium_ver}-{revision}"


def run_cmd(
    cmd: list[str | Path],
    *,
    cwd: Path | None = None,
    env: dict[str, str] | None = None,
    low_priority: bool = False,
) -> None:
    full_cmd = [str(part) for part in cmd]
    if low_priority and os.name != "nt":
        prefix: list[str] = []
        if shutil.which("nice"):
            prefix.extend(["nice", "-n", "19"])
        if shutil.which("ionice"):
            probe = subprocess.run(
                ["ionice", "-c", "3", "true"],
                check=False,
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
            )
            if probe.returncode == 0:
                prefix.extend(["ionice", "-c", "3"])
        full_cmd = prefix + full_cmd
    print("+", " ".join(full_cmd), flush=True)
    subprocess.run(full_cmd, cwd=cwd, env=env, check=True)


def replace_in_file(path: Path, old: str, new: str) -> None:
    if not path.is_file():
        return
    text = path.read_text(encoding="utf-8")
    updated = text.replace(old, new)
    if updated != text:
        path.write_text(updated, encoding="utf-8")


def link_force(target: Path, link_path: Path) -> None:
    link_path.parent.mkdir(parents=True, exist_ok=True)
    if link_path.is_symlink() or link_path.is_file():
        link_path.unlink()
    elif link_path.is_dir():
        shutil.rmtree(link_path)
    link_path.symlink_to(target)


def fetch_sources(
    root: Path,
    src_dir: Path,
    dl_cache: Path,
    *,
    with_crubit: bool = False,
) -> None:
    stamp = src_dir / ".downloaded.stamp"
    if stamp.is_file():
        print("[stage 1/8] Sources already present, skipping download/unpack.")
        return

    print("[stage 1/8] Downloading and unpacking Chromium sources...")
    dl_cache.mkdir(parents=True, exist_ok=True)
    run_cmd(
        ["uv", "run", root / "utils" / "downloads.py", "retrieve", "-i", root / "downloads.ini", "-c", dl_cache],
        cwd=root,
    )
    run_cmd(
        ["uv", "run", root / "utils" / "downloads.py", "unpack", "-i", root / "downloads.ini", "-c", dl_cache, src_dir],
        cwd=root,
    )

    if with_crubit:
        update_rust = src_dir / "tools" / "rust" / "update_rust.py"
        match = re.search(r"CRUBIT_REVISION\s*=\s*'([0-9a-f]+)'", update_rust.read_text(encoding="utf-8"))
        if not match:
            raise RuntimeError(f"Could not find CRUBIT_REVISION in {update_rust}")
        crubit_rev = match.group(1)

        crubit_dir = src_dir / "crubit"
        if crubit_dir.exists():
            shutil.rmtree(crubit_dir)
        run_cmd(
            ["git", "clone", "https://chromium.googlesource.com/external/github.com/google/crubit.git", crubit_dir],
            cwd=root,
        )
        run_cmd(["git", "checkout", crubit_rev], cwd=crubit_dir)
        toolchain_toml = crubit_dir / "rust-toolchain.toml"
        if toolchain_toml.exists():
            toolchain_toml.unlink()

    stamp.touch()


def apply_patches(root: Path, src_dir: Path, platform_name: str) -> None:
    stamp = src_dir / ".patched.stamp"
    if stamp.is_file():
        print("[stage 2/8] Binaries already pruned and patches applied.")
        return

    print(f"[stage 2/8] Pruning binaries and applying upstream + common + {platform_name} patches...")
    run_cmd(["uv", "run", root / "utils" / "prune_binaries.py", src_dir, root / "pruning.list"], cwd=root)
    patch_dirs: list[Path] = [
        root / "patches",
        root / "argentum" / "patches",
    ]
    platform_patches = root / "argentum" / "patches" / platform_name
    if (platform_patches / "series").is_file():
        patch_dirs.append(platform_patches)
    run_cmd(
        ["uv", "run", root / "utils" / "patches.py", "apply", src_dir, *patch_dirs],
        cwd=root,
    )
    stamp.touch()


def apply_domsub(root: Path, src_dir: Path) -> None:
    stamp = src_dir / ".domsub.stamp"
    if stamp.is_file():
        print("[stage 3/8] Domain substitution already applied.")
        return

    print("[stage 3/8] Applying domain substitution...")
    run_cmd(
        [
            "uv",
            "run",
            root / "utils" / "domain_substitution.py",
            "apply",
            "-r",
            root / "domain_regex.list",
            "-f",
            root / "domain_substitution.list",
            src_dir,
        ],
        cwd=root,
    )
    stamp.touch()


def apply_branding(root: Path, src_dir: Path) -> None:
    stamp = src_dir / ".branded.stamp"
    if stamp.is_file():
        print("[stage 4/8] Argentum branding already applied.")
        return

    print("[stage 4/8] Applying Argentum branding...")
    run_cmd(["uv", "run", root / "scripts" / "apply_branding.py", "--src", src_dir], cwd=root)
    stamp.touch()


def fix_tool_downloading(src_dir: Path) -> None:
    for rel in (
        "build/linux/sysroot_scripts/sysroots.json",
        "tools/clang/scripts/update.py",
        "tools/clang/scripts/build.py",
    ):
        replace_in_file(src_dir / rel, "commondatastorage.9oo91eapis.qjz9zk", "commondatastorage.googleapis.com")

    for rel in (
        "tools/clang/scripts/build.py",
        "tools/rust/build_rust.py",
        "tools/rust/build_bindgen.py",
    ):
        replace_in_file(src_dir / rel, "chromium.9oo91esource.qjz9zk", "chromium.googlesource.com")

    replace_in_file(
        src_dir / "tools/rust/build_rust.py",
        "chrome-infra-packages.8pp2p8t.qjz9zk",
        "chrome-infra-packages.appspot.com",
    )


def write_combined_gn_args(
    root: Path,
    out_dir: Path,
    platform_name: str,
    official: bool,
    extra_lines: list[str] | None = None,
) -> None:
    print("[stage 6/8] Writing GN args.gn...")
    out_dir.mkdir(parents=True, exist_ok=True)
    cfg_dir = root / "argentum" / "config"
    parts: list[str] = [
        (root / "flags.gn").read_text(encoding="utf-8"),
        (cfg_dir / "flags.common.gn").read_text(encoding="utf-8"),
        (cfg_dir / f"flags.{platform_name}.gn").read_text(encoding="utf-8"),
    ]
    if official:
        official_platform = cfg_dir / f"flags.{platform_name}.official.gn"
        official_common = cfg_dir / "flags.official.gn"
        if official_platform.is_file():
            parts.append(official_platform.read_text(encoding="utf-8"))
        elif official_common.is_file():
            parts.append(official_common.read_text(encoding="utf-8"))

    content = "\n".join(p.rstrip() for p in parts if p.strip())
    if extra_lines:
        content += "\n" + "\n".join(extra_lines)
    (out_dir / "args.gn").write_text(content + "\n", encoding="utf-8")


def bootstrap_and_run_gn(
    src_dir: Path,
    out_dir: Path,
    gn_env: dict[str, str],
    jobs: int,
    low_priority: bool,
) -> None:
    print("[stage 8/8] Bootstrapping GN and generating Ninja files...")
    gn_exe = "gn.exe" if os.name == "nt" else "gn"
    gn_bin = out_dir / gn_exe
    if not gn_bin.is_file():
        run_cmd(
            [
                "uv",
                "run",
                src_dir / "tools" / "gn" / "bootstrap" / "bootstrap.py",
                "-o",
                gn_bin,
                "--skip-generate-buildfiles",
                f"-j{jobs}",
            ],
            cwd=src_dir,
            env=gn_env,
            low_priority=low_priority,
        )
    run_cmd([gn_bin, "gen", "out/Default", "--fail-on-unused-args"], cwd=src_dir, env=gn_env)


def run_ninja(
    src_dir: Path,
    ninja_env: dict[str, str],
    jobs: int,
    load_limit: float | None,
    with_chromedriver: bool,
    low_priority: bool,
    extra_targets: list[str] | None = None,
) -> None:
    targets = ["chrome"]
    if with_chromedriver:
        targets.append("chromedriver")
    if extra_targets:
        targets.extend(extra_targets)

    cmd: list[str | Path] = ["ninja", "-C", "out/Default", "-j", str(jobs)]
    if load_limit is not None and os.name != "nt":
        cmd.extend(["-l", str(load_limit)])
    cmd.extend(targets)

    print(f"[build] Compiling Chromium with ninja (-j {jobs})...")
    run_cmd(cmd, cwd=src_dir, env=ninja_env, low_priority=low_priority)
