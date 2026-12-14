#!/usr/bin/env -S uv run python
"""Package a macOS Chromium build directory (out/Default) into a signed/notarized Argentum .dmg."""

import argparse
import os
import platform
import plistlib
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

from build_common import read_version_string, repo_root


def default_arch() -> str:
    machine = platform.machine().lower()
    if machine in ("arm64", "aarch64"):
        return "arm64"
    return "x64"


def find_app_bundle(build_dir: Path) -> Path:
    for name in ("Argentum.app", "Chromium.app"):
        candidate = build_dir / name
        if candidate.is_dir():
            return candidate
    raise FileNotFoundError(f"Expected Argentum.app or Chromium.app inside {build_dir}")


def build_go_launcher(root: Path, arch: str, out_bin: Path) -> bool:
    go_dir = root / "argentum" / "go"
    if not (go_dir / "go.mod").is_file():
        print("warning: argentum/go not present; skipping Go launcher build.", file=sys.stderr)
        return False

    go_bin = shutil.which("go")
    if not go_bin:
        raise RuntimeError("'go' compiler not found on PATH; cannot build Argentum macOS launcher.")

    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env["GOOS"] = "darwin"
    env["GOARCH"] = "arm64" if arch == "arm64" else "amd64"
    out_bin.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run(
        [go_bin, "build", "-trimpath", "-ldflags", "-s -w", "-o", str(out_bin), "./cmd/argentum"],
        cwd=go_dir,
        env=env,
        check=True,
    )
    return True


def stage_app_bundle(
    root: Path,
    build_dir: Path,
    stage_dir: Path,
    arch: str,
    *,
    geoip_db: Path | None = None,
    skip_go: bool = False,
) -> Path:
    src_app = find_app_bundle(build_dir)
    dst_app = stage_dir / "Argentum.app"
    shutil.copytree(src_app, dst_app, symlinks=True)

    macos_dir = dst_app / "Contents" / "MacOS"
    resources_dir = dst_app / "Contents" / "Resources"
    resources_dir.mkdir(parents=True, exist_ok=True)

    plist_path = dst_app / "Contents" / "Info.plist"
    with plist_path.open("rb") as f:
        plist = plistlib.load(f)
    orig_exec = plist.get("CFBundleExecutable", "Argentum")
    browser_bin = macos_dir / orig_exec
    if not browser_bin.is_file():
        for fallback in ("Argentum", "Chromium"):
            if (macos_dir / fallback).is_file():
                browser_bin = macos_dir / fallback
                break

    if not skip_go and (root / "argentum" / "go" / "go.mod").is_file():
        renamed_browser = macos_dir / "ArgentumBrowser"
        if browser_bin.is_file() and browser_bin != renamed_browser:
            browser_bin.rename(renamed_browser)
        build_go_launcher(root, arch, macos_dir / "Argentum")
        plist["CFBundleExecutable"] = "Argentum"
    else:
        plist["CFBundleExecutable"] = browser_bin.name

    plist["CFBundleName"] = "Argentum"
    plist["CFBundleDisplayName"] = "Argentum"
    plist["CFBundleIdentifier"] = "org.argentum.Argentum"
    with plist_path.open("wb") as f:
        plistlib.dump(plist, f)

    if geoip_db:
        shutil.copy2(geoip_db, resources_dir / "GeoLite2-City.mmdb")

    return dst_app


def sign_bundle(app_path: Path, identity: str | None) -> None:
    if not shutil.which("codesign"):
        raise RuntimeError("'codesign' is only available on macOS.")
    if identity:
        cmd = [
            "codesign",
            "--force",
            "--deep",
            "--options",
            "runtime",
            "--timestamp",
            "--sign",
            identity,
            str(app_path),
        ]
    else:
        cmd = ["codesign", "--force", "--deep", "--sign", "-", str(app_path)]
    subprocess.run(cmd, check=True)


def create_dmg(stage_dir: Path, dmg_path: Path) -> None:
    if not shutil.which("hdiutil"):
        raise RuntimeError("'hdiutil' is only available on macOS.")
    dmg_path.parent.mkdir(parents=True, exist_ok=True)
    if dmg_path.exists():
        dmg_path.unlink()
    apps_link = stage_dir / "Applications"
    if not apps_link.exists() and not apps_link.is_symlink():
        apps_link.symlink_to("/Applications")
    subprocess.run(
        [
            "hdiutil",
            "create",
            "-volname",
            "Argentum",
            "-srcfolder",
            str(stage_dir),
            "-ov",
            "-format",
            "UDZO",
            str(dmg_path),
        ],
        check=True,
    )


def notarize_dmg(dmg_path: Path, notary_profile: str | None) -> None:
    cmd = ["xcrun", "notarytool", "submit", str(dmg_path), "--wait"]
    if notary_profile:
        cmd.extend(["--keychain-profile", notary_profile])
    else:
        key_path = os.environ.get("APPLE_API_KEY_PATH", "")
        key_id = os.environ.get("APPLE_API_KEY_ID", "")
        issuer_id = os.environ.get("APPLE_API_ISSUER_ID", "")
        if not (key_path and key_id and issuer_id):
            raise RuntimeError(
                "Notarization requires --notary-profile or APPLE_API_KEY_PATH, APPLE_API_KEY_ID, APPLE_API_ISSUER_ID."
            )
        cmd.extend(["--key", key_path, "--key-id", key_id, "--issuer", issuer_id])
    subprocess.run(cmd, check=True)
    subprocess.run(["xcrun", "stapler", "staple", str(dmg_path)], check=True)


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--build-dir",
        type=Path,
        default=repo_root() / "build" / "src" / "out" / "Default",
        help="Chromium Ninja output directory (default: build/src/out/Default)",
    )
    parser.add_argument("--output", type=Path, default=None, help="Output .dmg path")
    parser.add_argument("--arch", choices=("arm64", "x64"), default=default_arch(), help="Target macOS architecture")
    parser.add_argument("--geoip-db", type=Path, default=None, help="Optional GeoLite2-City.mmdb to bundle")
    parser.add_argument("--sign-identity", default="", help="Apple Developer ID Application identity (blank = ad-hoc)")
    parser.add_argument("--notarize", action="store_true", help="Submit .dmg to Apple notarytool and staple ticket")
    parser.add_argument("--notary-profile", default="", help="Optional notarytool keychain profile name")
    parser.add_argument("--skip-go", action="store_true", help="Skip building Go launcher into Argentum.app")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    root = repo_root()
    build_dir = args.build_dir.resolve()
    version = read_version_string(root)
    default_out = root / "build" / "dist" / f"Argentum-{version}-macos-{args.arch}.dmg"
    dmg_path = (args.output or default_out).resolve()
    geoip_db = args.geoip_db.resolve() if args.geoip_db else None

    with tempfile.TemporaryDirectory(prefix="argentum-macos-pkg-") as tmpdir:
        stage_dir = Path(tmpdir) / "stage"
        stage_dir.mkdir(parents=True, exist_ok=True)
        app_path = stage_app_bundle(
            root,
            build_dir,
            stage_dir,
            args.arch,
            geoip_db=geoip_db,
            skip_go=args.skip_go,
        )
        sign_bundle(app_path, args.sign_identity or None)
        create_dmg(stage_dir, dmg_path)

    if args.sign_identity:
        subprocess.run(
            ["codesign", "--force", "--timestamp", "--sign", args.sign_identity, str(dmg_path)],
            check=True,
        )
    if args.notarize:
        notarize_dmg(dmg_path, args.notary_profile or None)

    size_mb = dmg_path.stat().st_size / (1024 * 1024)
    print(f"created {dmg_path} ({size_mb:.2f} MiB)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
