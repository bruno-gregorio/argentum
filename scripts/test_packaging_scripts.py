#!/usr/bin/env -S uv run python
"""Hermetic pytest suite for build_common and the portable parts of the packaging scripts."""

from __future__ import annotations

import os
import plistlib
import sys
import zipfile
from pathlib import Path

import pytest

SCRIPTS_DIR = Path(__file__).resolve().parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import build_common  # noqa: E402
import package_appimage  # noqa: E402
import package_macos  # noqa: E402
import package_windows  # noqa: E402


def _write(root: Path, files: dict[str, str]) -> None:
    for rel, text in files.items():
        (root / rel).parent.mkdir(parents=True, exist_ok=True)
        (root / rel).write_text(text, encoding="utf-8")


def _tree(root: Path) -> set[str]:
    return {p.relative_to(root).as_posix() for p in root.rglob("*") if p.is_file() or p.is_symlink()}


def test_read_version_string(tmp_path: Path) -> None:
    _write(tmp_path, {"chromium_version.txt": "159.0.1.2\n", "revision.txt": "3\n"})
    assert build_common.read_version_string(tmp_path) == "159.0.1.2-3"
    assert package_appimage.read_version_string(tmp_path) == "159.0.1.2-3"


def test_replace_in_file_leaves_other_files_alone(tmp_path: Path) -> None:
    _write(tmp_path, {"a": "x y x", "b": "z"})
    os.utime(tmp_path / "b", (1, 1))
    for name in ("a", "b", "missing"):
        build_common.replace_in_file(tmp_path / name, "x", "w")
    assert (tmp_path / "a").read_text(encoding="utf-8") == "w y w"
    # An untouched timestamp keeps ninja from rebuilding.
    assert (tmp_path / "b").stat().st_mtime == 1
    assert not (tmp_path / "missing").exists()


@pytest.mark.skipif(os.name == "nt", reason="symlinks need privileges on Windows")
def test_link_force_replaces_anything(tmp_path: Path) -> None:
    _write(tmp_path, {"target": "t", "file": "f", "dir/inner": "i"})
    (tmp_path / "broken").symlink_to("nowhere")
    for name in ("file", "dir", "broken", "new/nested"):
        build_common.link_force(tmp_path / "target", tmp_path / name)
        assert (tmp_path / name).read_text(encoding="utf-8") == "t"


def test_gn_args_layers(tmp_path: Path) -> None:
    _write(
        tmp_path,
        {
            "flags.gn": "upstream=1\n",
            "argentum/config/flags.common.gn": "common=1\n\n",
            "argentum/config/flags.linux.gn": "linux=1\n",
            "argentum/config/flags.macos.gn": "macos=1\n",
            "argentum/config/flags.official.gn": "official=1\n",
            "argentum/config/flags.linux.official.gn": "linux_official=1\n",
        },
    )

    def args_gn(platform: str, official: bool, extra: list[str] | None = None) -> list[str]:
        build_common.write_combined_gn_args(tmp_path, tmp_path / "out", platform, official, extra)
        return (tmp_path / "out/args.gn").read_text(encoding="utf-8").splitlines()

    assert args_gn("linux", False, ["extra=1"]) == ["upstream=1", "common=1", "linux=1", "extra=1"]
    assert args_gn("linux", True) == ["upstream=1", "common=1", "linux=1", "linux_official=1"]
    assert args_gn("macos", True) == ["upstream=1", "common=1", "macos=1", "official=1"]


@pytest.mark.skipif(os.name == "nt", reason="AppImages are built on Linux")
def test_appdir_layout(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    def rasterize(_backend: str, _svg: Path, width: int, _height: int, out: Path) -> None:
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_text(str(width), encoding="utf-8")

    monkeypatch.setattr(package_appimage, "detect_rasterizer", lambda: "fake")
    monkeypatch.setattr(package_appimage, "rasterize_png", rasterize)
    monkeypatch.setattr(package_appimage.shutil, "which", lambda _name: None)
    build = tmp_path / "build"
    _write(
        build,
        {"chrome": "bin", "icudtl.dat": "", "a.pak": "", "libx.so.1": "", "locales/pt-BR.pak": "", "obj/junk.o": "",
         "args.gn": ""},
    )
    (build / "libx.so").symlink_to("libx.so.1")
    _write(tmp_path, {"logo.svg": "<svg/>", "launcher": "go"})
    appdir = tmp_path / "AppDir"
    _write(appdir, {"stale": ""})

    package_appimage.stage_appdir(appdir, build, tmp_path / "logo.svg", tmp_path, "x86_64", tmp_path / "launcher")
    files = _tree(appdir)
    runtime = {f.removeprefix("usr/lib/argentum/") for f in files if f.startswith("usr/lib/argentum/")}
    assert runtime == {"chrome", "icudtl.dat", "a.pak", "libx.so", "libx.so.1", "locales/pt-BR.pak"}
    assert os.readlink(appdir / "usr/lib/argentum/libx.so") == "libx.so.1"
    assert "stale" not in files
    assert {"AppRun", "argentum.desktop", "argentum.svg", "argentum.png", ".DirIcon"} <= files
    for name in ("AppRun", "usr/bin/argentum"):
        assert os.access(appdir / name, os.X_OK), name
    assert (appdir / "usr/bin/argentum").read_text(encoding="utf-8") == "go"
    assert (appdir / "argentum.png").read_text(encoding="utf-8") == "256"


def test_windows_zip(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    build, stage = tmp_path / "build", tmp_path / "stage"
    _write(build, {"chrome.exe": "", "chrome.dll": "", "a.pak": "", "locales/en-US.pak": "", "chrome.pdb": ""})
    _write(tmp_path, {"geo.mmdb": ""})

    def build_launcher(_root: Path, _arch: str, out: Path) -> bool:
        out.write_text("go", encoding="utf-8")
        return True

    monkeypatch.setattr(package_windows, "build_go_launcher", build_launcher)
    entry = package_windows.stage_windows_runtime(tmp_path, build, stage, "x64", geoip_db=tmp_path / "geo.mmdb")
    assert entry == "argentum.exe"
    package_windows.create_zip(stage, tmp_path / "dist/a.zip")
    with zipfile.ZipFile(tmp_path / "dist/a.zip") as archive:
        assert {name.replace("\\", "/") for name in archive.namelist()} == {
            "Argentum/argentum.exe",
            "Argentum/chrome.exe",
            "Argentum/chrome.dll",
            "Argentum/a.pak",
            "Argentum/locales/en-US.pak",
            "Argentum/GeoLite2-City.mmdb",
        }
    assert package_windows.stage_windows_runtime(tmp_path, build, tmp_path / "s2", "x64", skip_go=True) == "chrome.exe"


def test_nsis_template_fills_every_field() -> None:
    script = package_windows.NSIS_TEMPLATE.format(out_exe="out.exe", stage_dir="C:\\stage", entry_exe="argentum.exe")
    assert 'OutFile "out.exe"' in script
    assert 'File /r "C:\\stage\\*.*"' in script
    assert '"$INSTDIR\\argentum.exe"' in script
    assert "{" not in script


@pytest.mark.parametrize("skip_go", [False, True])
def test_macos_bundle(tmp_path: Path, monkeypatch: pytest.MonkeyPatch, skip_go: bool) -> None:
    _write(tmp_path, {"build/Chromium.app/Contents/MacOS/Chromium": "browser", "argentum/go/go.mod": ""})
    with (tmp_path / "build/Chromium.app/Contents/Info.plist").open("wb") as f:
        plistlib.dump({"CFBundleExecutable": "Chromium", "CFBundleVersion": "1"}, f)

    def build_launcher(_root: Path, _arch: str, out: Path) -> bool:
        out.write_text("go", encoding="utf-8")
        return True

    monkeypatch.setattr(package_macos, "build_go_launcher", build_launcher)
    app = package_macos.stage_app_bundle(tmp_path, tmp_path / "build", tmp_path / "stage", "arm64", skip_go=skip_go)
    with (app / "Contents/Info.plist").open("rb") as f:
        plist = plistlib.load(f)
    assert app.name == "Argentum.app"
    assert plist["CFBundleIdentifier"] == "org.argentum.Argentum"
    assert plist["CFBundleVersion"] == "1"
    contents = {p.name: p.read_text(encoding="utf-8") for p in (app / "Contents/MacOS").iterdir()}
    if skip_go:
        assert (plist["CFBundleExecutable"], contents) == ("Chromium", {"Chromium": "browser"})
    else:
        assert (plist["CFBundleExecutable"], contents) == ("Argentum", {"Argentum": "go", "ArgentumBrowser": "browser"})


def test_macos_bundle_must_exist(tmp_path: Path) -> None:
    with pytest.raises(FileNotFoundError):
        package_macos.find_app_bundle(tmp_path)
