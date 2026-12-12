#!/usr/bin/env -S uv run python
"""Resumable, resource-throttled Linux Chromium build and AppImage pipeline."""

import argparse
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path


def repo_root() -> Path:
    return Path(__file__).resolve().parent.parent


def run_cmd(
    cmd: list[str],
    *,
    cwd: Path | None = None,
    env: dict[str, str] | None = None,
    low_priority: bool = False,
) -> None:
    full_cmd = list(cmd)
    if low_priority:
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
    print("+", " ".join(str(x) for x in full_cmd), flush=True)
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


def fetch_sources(root: Path, src_dir: Path, dl_cache: Path) -> None:
    stamp = src_dir / ".downloaded.stamp"
    if stamp.is_file():
        print("[stage 1/8] Sources already present, skipping download/unpack.")
        return

    print("[stage 1/8] Downloading and unpacking Chromium sources...")
    dl_cache.mkdir(parents=True, exist_ok=True)
    run_cmd(
        ["uv", "run", str(root / "utils" / "downloads.py"), "retrieve", "-i", str(root / "downloads.ini"), "-c", str(dl_cache)],
        cwd=root,
    )
    run_cmd(
        ["uv", "run", str(root / "utils" / "downloads.py"), "unpack", "-i", str(root / "downloads.ini"), "-c", str(dl_cache), str(src_dir)],
        cwd=root,
    )

    update_rust = src_dir / "tools" / "rust" / "update_rust.py"
    match = re.search(r"CRUBIT_REVISION\s*=\s*'([0-9a-f]+)'", update_rust.read_text(encoding="utf-8"))
    if not match:
        raise RuntimeError(f"Could not find CRUBIT_REVISION in {update_rust}")
    crubit_rev = match.group(1)

    crubit_dir = src_dir / "crubit"
    if crubit_dir.exists():
        shutil.rmtree(crubit_dir)
    run_cmd(
        ["git", "clone", "https://chromium.googlesource.com/external/github.com/google/crubit.git", str(crubit_dir)],
        cwd=root,
    )
    run_cmd(["git", "checkout", crubit_rev], cwd=crubit_dir)
    toolchain_toml = crubit_dir / "rust-toolchain.toml"
    if toolchain_toml.exists():
        toolchain_toml.unlink()

    stamp.touch()


def apply_patches(root: Path, src_dir: Path) -> None:
    stamp = src_dir / ".patched.stamp"
    if stamp.is_file():
        print("[stage 2/8] Binaries already pruned and patches applied.")
        return

    print("[stage 2/8] Pruning binaries and applying upstream + Linux patches...")
    run_cmd(["uv", "run", str(root / "utils" / "prune_binaries.py"), str(src_dir), str(root / "pruning.list")], cwd=root)
    run_cmd(
        [
            "uv",
            "run",
            str(root / "utils" / "patches.py"),
            "apply",
            str(src_dir),
            str(root / "patches"),
            str(root / "argentum" / "patches"),
        ],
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
            str(root / "utils" / "domain_substitution.py"),
            "apply",
            "-r",
            str(root / "domain_regex.list"),
            "-f",
            str(root / "domain_substitution.list"),
            str(src_dir),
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
    run_cmd(["uv", "run", str(root / "scripts" / "apply_branding.py"), "--src", str(src_dir)], cwd=root)
    stamp.touch()


def install_rustup(src_dir: Path, rust_env: dict[str, str]) -> None:
    stamp = src_dir / ".rustup.stamp"
    if stamp.is_file():
        print("[stage 5/8] Rustup toolchain already installed.")
        return

    print("[stage 5/8] Installing stable Rust toolchain via rustup...")
    run_cmd(
        [
            "bash",
            "-c",
            'curl --proto "=https" --tlsv1.2 -sSf https://sh.rustup.rs | sh -s -- --no-modify-path -y',
        ],
        env=rust_env,
    )
    rustup_bin = str(Path(rust_env["CARGO_HOME"]) / "bin" / "rustup")
    run_cmd([rustup_bin, "default", "stable"], env=rust_env)
    run_cmd([rustup_bin, "component", "add", "rust-src", "rustc-dev", "llvm-tools", "rustfmt"], env=rust_env)
    stamp.touch()


def write_gn_args(root: Path, out_dir: Path, rust_env: dict[str, str], official: bool) -> None:
    print("[stage 6/8] Writing GN args.gn...")
    out_dir.mkdir(parents=True, exist_ok=True)
    parts = [
        (root / "flags.gn").read_text(encoding="utf-8"),
        (root / "argentum" / "config" / "flags.linux.gn").read_text(encoding="utf-8"),
    ]
    if official:
        parts.append((root / "argentum" / "config" / "flags.linux.official.gn").read_text(encoding="utf-8"))

    rustc = str(Path(rust_env["CARGO_HOME"]) / "bin" / "rustc")
    host_tuple = subprocess.check_output([rustc, "--print", "host-tuple"], env=rust_env, text=True).strip()
    rustc_ver = subprocess.check_output([rustc, "--version"], env=rust_env, text=True).strip().split()[1]
    rust_sysroot = Path(rust_env["RUSTUP_HOME"]) / "toolchains" / f"stable-{host_tuple}"

    extra = [
        f'rust_sysroot_absolute="{rust_sysroot}/"',
        f'rustc_version="{rustc_ver}"',
        'target_cpu="x64"',
        'v8_target_cpu="x64"',
    ]
    (out_dir / "args.gn").write_text("\n".join(p.rstrip() for p in parts) + "\n" + "\n".join(extra) + "\n", encoding="utf-8")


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


def setup_toolchain(src_dir: Path, rust_env: dict[str, str], jobs: int, low_priority: bool) -> None:
    stamp = src_dir / ".toolchain.stamp"
    if stamp.is_file():
        print("[stage 7/8] Toolchain and crubit already set up.")
        return

    print("[stage 7/8] Setting up LLVM/Rust/sysroot, system tool symlinks, and crubit...")
    fix_tool_downloading(src_dir)

    run_cmd(["uv", "run", str(src_dir / "tools" / "rust" / "update_rust.py")], cwd=src_dir, env=rust_env)
    run_cmd(["uv", "run", str(src_dir / "tools" / "clang" / "scripts" / "update.py")], cwd=src_dir, env=rust_env)
    run_cmd(
        ["uv", "run", str(src_dir / "build" / "linux" / "sysroot_scripts" / "install-sysroot.py"), "--arch=x64"],
        cwd=src_dir,
        env=rust_env,
    )

    for tool, rel_dst in (
        ("node", "third_party/node/linux/node-linux-x64/bin/node"),
        ("gperf", "third_party/gperf/cipd/bin/gperf"),
        ("go", "third_party/dawn/tools/golang/linux-amd64/bin/go"),
        ("clang-format", "buildtools/linux64-format/clang-format"),
        ("tsc", "third_party/typescript/linux-amd64/src/lib/tsc"),
    ):
        found = shutil.which(tool)
        if not found:
            raise RuntimeError(f"Required system tool not found on PATH: {tool}")
        link_force(Path(found), src_dir / rel_dst)

    esbuild_modules = Path("/usr/lib/node_modules/esbuild")
    if not esbuild_modules.exists():
        raise RuntimeError(f"Expected system esbuild node_modules directory at {esbuild_modules}")
    link_force(esbuild_modules, src_dir / "third_party/devtools-frontend/src/node_modules/esbuild")
    link_force(src_dir / "crubit", src_dir / "third_party/rust-toolchain/crubit/lib/third_party/crubit")

    clang_bin = src_dir / "third_party" / "llvm-build" / "Release+Asserts" / "bin"
    clang_cc = clang_bin / "clang"
    clang_cxx = clang_bin / "clang++"
    resource_dir = subprocess.check_output([str(clang_cc), "--print-resource-dir"], text=True).strip()

    rustc = str(Path(rust_env["CARGO_HOME"]) / "bin" / "rustc")
    host_tuple = subprocess.check_output([rustc, "--print", "host-tuple"], env=rust_env, text=True).strip()
    rustc_libs = Path(rust_env["RUSTUP_HOME"]) / "toolchains" / f"stable-{host_tuple}" / "lib" / "rustlib" / host_tuple / "lib"

    crubit_env = rust_env.copy()
    crubit_env["CC"] = str(clang_cc)
    crubit_env["CXX"] = str(clang_cxx)
    crubit_env["AR"] = str(clang_bin / "llvm-ar")
    crubit_env["NM"] = str(clang_bin / "llvm-nm")
    crubit_env["LLVM_BIN"] = str(clang_bin)
    extra_c_flags = f"-resource-dir={resource_dir} -B{clang_bin}"
    for var in ("CFLAGS", "CXXFLAGS", "CPPFLAGS"):
        crubit_env[var] = f"{crubit_env.get(var, '')} {extra_c_flags}".strip()
    crubit_env["CARGO_TARGET_DIR"] = "target"
    crubit_env["RUSTC_BOOTSTRAP"] = "1"
    crubit_env["RUSTFLAGS"] = f"{crubit_env.get('RUSTFLAGS', '')} -Clink-args=-Wl,-z,origin -Clink-args=-Wl,-rpath,{rustc_libs}".strip()

    crubit_repo = src_dir / "third_party" / "rust-toolchain" / "crubit" / "lib" / "third_party" / "crubit"
    cargo_bin = str(Path(rust_env["CARGO_HOME"]) / "bin" / "cargo")
    run_cmd(
        [cargo_bin, "build", "--locked", "--release", "-j", str(jobs), "-p", "cc_bindings_from_rs", "--bin", "cc_bindings_from_rs"],
        cwd=crubit_repo,
        env=crubit_env,
        low_priority=low_priority,
    )
    crubit_out = src_dir / "third_party" / "rust-toolchain" / "crubit" / "bin"
    crubit_out.mkdir(parents=True, exist_ok=True)
    shutil.copy2(crubit_repo / "target" / "release" / "cc_bindings_from_rs", crubit_out / "cc_bindings_from_rs")
    stamp.touch()


def gn_gen(src_dir: Path, out_dir: Path, rust_env: dict[str, str], jobs: int, low_priority: bool) -> None:
    print("[stage 8/8] Bootstrapping GN and generating Ninja files...")
    gn_env = rust_env.copy()
    clang_bin = src_dir / "third_party" / "llvm-build" / "Release+Asserts" / "bin"
    clang_cc = clang_bin / "clang"
    clang_cxx = clang_bin / "clang++"
    resource_dir = subprocess.check_output([str(clang_cc), "--print-resource-dir"], text=True).strip()
    gn_env["CC"] = str(clang_cc)
    gn_env["CXX"] = str(clang_cxx)
    gn_env["LD"] = str(clang_cxx)
    gn_env["AR"] = str(clang_bin / "llvm-ar")
    gn_env["NM"] = str(clang_bin / "llvm-nm")
    gn_env["LLVM_BIN"] = str(clang_bin)
    extra_c_flags = f"-resource-dir={resource_dir} -B{clang_bin}"
    for var in ("CFLAGS", "CXXFLAGS", "CPPFLAGS"):
        gn_env[var] = f"{gn_env.get(var, '')} {extra_c_flags}".strip()

    gn_bin = out_dir / "gn"
    if not gn_bin.is_file():
        run_cmd(
            [
                "uv",
                "run",
                str(src_dir / "tools" / "gn" / "bootstrap" / "bootstrap.py"),
                "-o",
                str(gn_bin),
                "--skip-generate-buildfiles",
                f"-j{jobs}",
            ],
            cwd=src_dir,
            env=gn_env,
            low_priority=low_priority,
        )
    run_cmd([str(gn_bin), "gen", "out/Default", "--fail-on-unused-args"], cwd=src_dir, env=gn_env)


def run_ninja(
    src_dir: Path,
    rust_env: dict[str, str],
    jobs: int,
    load_limit: float,
    with_chromedriver: bool,
    low_priority: bool,
) -> None:
    print(f"[build] Compiling Chromium with ninja (-j {jobs} -l {load_limit})...")
    ninja_env = rust_env.copy()
    ninja_env["RUSTC_BOOTSTRAP"] = "1"
    ninja_env["RUSTFLAGS"] = (
        f"{ninja_env.get('RUSTFLAGS', '')} -Clink-args=-Wl,-z,origin -Clink-args=-Wl,-rpath,$ORIGIN/../lib"
    ).strip()
    targets = ["chrome"]
    if with_chromedriver:
        targets.append("chromedriver")
    run_cmd(
        ["ninja", "-C", "out/Default", "-j", str(jobs), "-l", str(load_limit), *targets],
        cwd=src_dir,
        env=ninja_env,
        low_priority=low_priority,
    )


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--jobs", type=int, default=4, help="Parallel build jobs for ninja/cargo/gn (default: 4)")
    parser.add_argument(
        "--load-limit",
        type=float,
        default=None,
        help="Ninja load average limit -l (default: same as --jobs)",
    )
    parser.add_argument("--official", action="store_true", help="Enable official build + ThinLTO flags")
    parser.add_argument("--gn-only", action="store_true", help="Stop after gn gen without running ninja")
    parser.add_argument("--skip-package", action="store_true", help="Skip AppImage packaging after ninja")
    parser.add_argument("--with-chromedriver", action="store_true", help="Also build chromedriver target")
    parser.add_argument("--no-low-priority", action="store_true", help="Disable nice/ionice CPU/IO throttling")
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

    rust_env = os.environ.copy()
    rustup_home = src_dir / "rustup"
    rustup_home.mkdir(parents=True, exist_ok=True)
    rust_env["RUSTUP_HOME"] = str(rustup_home)
    rust_env["CARGO_HOME"] = str(rustup_home)
    rust_env["PATH"] = f"{rustup_home / 'bin'}:{rust_env.get('PATH', '')}"

    fetch_sources(root, src_dir, dl_cache)
    apply_patches(root, src_dir)
    apply_domsub(root, src_dir)
    apply_branding(root, src_dir)
    install_rustup(src_dir, rust_env)
    write_gn_args(root, out_dir, rust_env, args.official)
    setup_toolchain(src_dir, rust_env, args.jobs, low_priority)
    gn_gen(src_dir, out_dir, rust_env, args.jobs, low_priority)

    if args.gn_only:
        return 0

    run_ninja(src_dir, rust_env, args.jobs, load_limit, args.with_chromedriver, low_priority)

    if not args.skip_package:
        print("[package] Creating Argentum AppImage...")
        run_cmd(["uv", "run", str(root / "scripts" / "package_appimage.py"), "--build-dir", str(out_dir)], cwd=root)

    return 0


if __name__ == "__main__":
    raise SystemExit(main())

