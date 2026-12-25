#!/usr/bin/env -S uv run python
"""Package a Windows Chromium build directory (out/Default) into portable .zip and optional NSIS installer."""

import argparse
import os
import shutil
import subprocess
import sys
import tempfile
import zipfile
from pathlib import Path

from build_common import read_version_string, repo_root

NAMED_RUNTIME_FILES = (
    "chrome.exe",
    "chrome_elf.dll",
    "chrome_proxy.exe",
    "chrome_pwa_launcher.exe",
    "elevation_service.exe",
    "icudtl.dat",
    "v8_context_snapshot.bin",
    "snapshot_blob.bin",
    "vk_swiftshader_icd.json",
)

RUNTIME_GLOBS = ("*.dll", "*.pak", "*.bin", "*.manifest")
RUNTIME_DIRS = ("locales", "MEIPreload", "WidevineCdm", "resources", "swiftshader")

NSIS_TEMPLATE = """Unicode True
Name "Argentum"
OutFile "{out_exe}"
InstallDir "$LOCALAPPDATA\\Programs\\Argentum"
RequestExecutionLevel user

Page Directory
Page InstFiles
UninstPage Confirm
UninstPage InstFiles

Section "Argentum"
  SetOutPath "$INSTDIR"
  File /r "{stage_dir}\\*.*"
  WriteUninstaller "$INSTDIR\\uninstall.exe"
  CreateDirectory "$SMPROGRAMS\\Argentum"
  CreateShortcut "$SMPROGRAMS\\Argentum\\Argentum.lnk" "$INSTDIR\\{entry_exe}"
  CreateShortcut "$SMPROGRAMS\\Argentum\\Uninstall Argentum.lnk" "$INSTDIR\\uninstall.exe"
  CreateShortcut "$DESKTOP\\Argentum.lnk" "$INSTDIR\\{entry_exe}"
SectionEnd

Section "Uninstall"
  Delete "$DESKTOP\\Argentum.lnk"
  RMDir /r "$SMPROGRAMS\\Argentum"
  RMDir /r "$INSTDIR"
SectionEnd
"""


def build_go_launcher(root: Path, arch: str, out_exe: Path) -> bool:
    go_dir = root / "argentum" / "go"
    if not (go_dir / "go.mod").is_file():
        print("warning: argentum/go not present; skipping Go launcher build.", file=sys.stderr)
        return False

    go_bin = shutil.which("go")
    if not go_bin:
        raise RuntimeError("'go' compiler not found on PATH; cannot build Argentum Windows launcher.")

    env = os.environ.copy()
    env["CGO_ENABLED"] = "0"
    env["GOOS"] = "windows"
    env["GOARCH"] = "arm64" if arch == "arm64" else "amd64"
    out_exe.parent.mkdir(parents=True, exist_ok=True)
    subprocess.run(
        [go_bin, "build", "-trimpath", "-ldflags", "-s -w", "-o", str(out_exe), "./cmd/argentum"],
        cwd=go_dir,
        env=env,
        check=True,
    )
    return True


def stage_windows_runtime(
    root: Path,
    build_dir: Path,
    stage_dir: Path,
    arch: str,
    *,
    geoip_db: Path | None = None,
    skip_go: bool = False,
) -> str:
    stage_dir.mkdir(parents=True, exist_ok=True)
    copied: set[str] = set()

    for name in NAMED_RUNTIME_FILES:
        src = build_dir / name
        if src.is_file():
            shutil.copy2(src, stage_dir / name)
            copied.add(name)

    for pattern in RUNTIME_GLOBS:
        for src in sorted(build_dir.glob(pattern)):
            if src.name in copied or src.is_dir():
                continue
            shutil.copy2(src, stage_dir / src.name)
            copied.add(src.name)

    for dirname in RUNTIME_DIRS:
        src = build_dir / dirname
        if src.is_dir():
            shutil.copytree(src, stage_dir / dirname, dirs_exist_ok=True)

    entry_exe = "chrome.exe"
    if not skip_go and build_go_launcher(root, arch, stage_dir / "argentum.exe"):
        entry_exe = "argentum.exe"

    if geoip_db:
        shutil.copy2(geoip_db, stage_dir / "GeoLite2-City.mmdb")

    return entry_exe


def create_zip(stage_dir: Path, zip_path: Path) -> None:
    zip_path.parent.mkdir(parents=True, exist_ok=True)
    with zipfile.ZipFile(zip_path, "w", compression=zipfile.ZIP_DEFLATED, compresslevel=6) as zf:
        for path in sorted(stage_dir.rglob("*")):
            if path.is_file():
                zf.write(path, arcname=str(Path("Argentum") / path.relative_to(stage_dir)))


def create_nsis_installer(stage_dir: Path, installer_path: Path, entry_exe: str) -> None:
    makensis = shutil.which("makensis")
    if not makensis:
        raise RuntimeError("'makensis' (NSIS) not found on PATH; cannot build Windows installer.")
    installer_path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="argentum-nsis-") as tmpdir:
        nsi_path = Path(tmpdir) / "argentum.nsi"
        nsi_path.write_text(
            NSIS_TEMPLATE.format(
                out_exe=str(installer_path),
                stage_dir=str(stage_dir),
                entry_exe=entry_exe,
            ),
            encoding="utf-8",
        )
        subprocess.run([makensis, str(nsi_path)], check=True)


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--build-dir",
        type=Path,
        default=repo_root() / "build" / "src" / "out" / "Default",
        help="Chromium Ninja output directory (default: build/src/out/Default)",
    )
    parser.add_argument("--output", type=Path, default=None, help="Output portable .zip path")
    parser.add_argument("--installer-output", type=Path, default=None, help="Output NSIS setup .exe path")
    parser.add_argument("--installer", action="store_true", help="Also build NSIS setup .exe via makensis")
    parser.add_argument("--arch", choices=("x64", "arm64"), default="x64", help="Target Windows architecture")
    parser.add_argument("--geoip-db", type=Path, default=None, help="Optional GeoLite2-City.mmdb to bundle")
    parser.add_argument("--skip-go", action="store_true", help="Skip building Go launcher argentum.exe")
    return parser.parse_args()


def main() -> int:
    args = parse_args()
    root = repo_root()
    build_dir = args.build_dir.resolve()
    if not (build_dir / "chrome.exe").is_file():
        print(f"error: Windows Chromium binary not found: {build_dir / 'chrome.exe'}", file=sys.stderr)
        return 1

    version = read_version_string(root)
    zip_path = (args.output or (root / "build" / "dist" / f"Argentum-{version}-windows-{args.arch}.zip")).resolve()
    installer_path = (
        args.installer_output
        or (root / "build" / "dist" / f"Argentum-{version}-windows-{args.arch}-setup.exe")
    ).resolve()
    geoip_db = args.geoip_db.resolve() if args.geoip_db else None

    with tempfile.TemporaryDirectory(prefix="argentum-win-pkg-") as tmpdir:
        stage_dir = Path(tmpdir) / "Argentum"
        entry_exe = stage_windows_runtime(
            root,
            build_dir,
            stage_dir,
            args.arch,
            geoip_db=geoip_db,
            skip_go=args.skip_go,
        )
        create_zip(stage_dir, zip_path)
        print(f"created {zip_path} ({zip_path.stat().st_size / (1024 * 1024):.2f} MiB)")

        if args.installer:
            create_nsis_installer(stage_dir, installer_path, entry_exe)
            print(f"created {installer_path} ({installer_path.stat().st_size / (1024 * 1024):.2f} MiB)")

    return 0


if __name__ == "__main__":
    raise SystemExit(main())
