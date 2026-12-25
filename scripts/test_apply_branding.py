#!/usr/bin/env -S uv run python
"""Hermetic pytest suite for apply_branding."""

from __future__ import annotations

import struct
import sys
from pathlib import Path

import pytest

SCRIPTS_DIR = Path(__file__).resolve().parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

import apply_branding as branding  # noqa: E402


def _fake_png(width: int, height: int) -> bytes:
    return branding.PNG_SIGNATURE + struct.pack(">I4sII", 13, b"IHDR", width, height)


@pytest.fixture
def fake_rasterizer(monkeypatch: pytest.MonkeyPatch) -> None:
    def rasterize(_backend: str, _svg: Path, width: int, height: int, out: Path) -> None:
        out.parent.mkdir(parents=True, exist_ok=True)
        out.write_bytes(_fake_png(width, height))

    monkeypatch.setattr(branding, "rasterize_png", rasterize)
    monkeypatch.setattr(branding, "detect_ico_tool", lambda: None)


# IDs come from Chromium's own tools/grit (tclib.GenerateMessageId). A wrong ID silently drops a translation.
@pytest.mark.parametrize(
    ("text", "meaning", "expected"),
    [
        ("Chromium", "", "7337881442233988129"),
        ("About Chromium", "menu", "3337056254066393858"),
        ("Open BEGIN_LINKChromiumEND_LINK settings", "x", "2668116228823822823"),
        ("Chrome", "", "1759842336958782510"),
    ],
)
def test_message_ids_match_grit(text: str, meaning: str, expected: str) -> None:
    assert branding.grit_message_id(text, meaning) == expected


def test_presentable_text_uses_placeholder_names() -> None:
    body = '\n  Open <ph name="BEGIN_LINK">&lt;a&gt;</ph>Chromium<ph name="end_link"/> &amp; go\n'
    assert branding.message_presentable_text(body) == "Open BEGIN_LINKChromiumEND_LINK & go"


@pytest.mark.parametrize(
    ("name", "body", "expected"),
    [
        ("IDS_X", "Chromium on ChromiumOS", "Argentum on ChromiumOS"),
        ("IDS_X", '<ph name="P">Chromium<ex>1</ex></ph> Chromium', '<ph name="P">Chromium<ex>1</ex></ph> Argentum'),
        ("IDS_ABOUT_VERSION_COMPANY_NAME", "The Chromium Authors", "Argentum"),
        ("IDS_ABOUT_VERSION_COPYRIGHT", "The Chromium Authors", "The Argentum and Chromium Authors"),
        ("IDS_ABOUT_VERSION_COPYRIGHT", "The Argentum and Chromium Authors", "The Argentum and Chromium Authors"),
        (
            "IDS_VERSION_UI_LICENSE",
            'Chromium: <ph name="BEGIN_LINK_CHROMIUM">a</ph>Chromium<ph name="END_LINK_CHROMIUM">b</ph> Chromium',
            'Argentum: <ph name="BEGIN_LINK_CHROMIUM">a</ph>Chromium<ph name="END_LINK_CHROMIUM">b</ph> Argentum',
        ),
    ],
)
def test_transform_message_body(name: str, body: str, expected: str) -> None:
    assert branding.transform_message_body(body, name) == expected


def test_translations_follow_their_rebranded_messages(tmp_path: Path) -> None:
    grd, xtb = tmp_path / "strings.grd", tmp_path / "strings_pt-BR.xtb"
    about, other = branding.grit_message_id("About Chromium", "menu"), branding.grit_message_id("Settings")
    grd.write_text(
        '<message name="IDS_ABOUT" meaning="menu">\n  About Chromium\n</message>\n'
        '<message name="IDS_OTHER">\n  Settings\n</message>\n',
        encoding="utf-8",
    )
    xtb.write_text(
        f'<translation id="{about}">Sobre o Chromium</translation>\n'
        f'<translation id="{other}">Configurações</translation>\n',
        encoding="utf-8",
    )
    before = grd.read_text(encoding="utf-8"), xtb.read_text(encoding="utf-8")

    assert branding.rebrand_grd_file(grd, dry_run=True)
    assert grd.read_text(encoding="utf-8") == before[0]

    id_map = branding.rebrand_grd_file(grd, dry_run=False)
    branding.rebrand_xtb_file(xtb, id_map, dry_run=False)
    new_id = branding.grit_message_id("About Argentum", "menu")
    assert id_map == {about: (new_id, "IDS_ABOUT")}
    assert "About Argentum" in grd.read_text(encoding="utf-8")
    assert xtb.read_text(encoding="utf-8") == (
        f'<translation id="{new_id}">Sobre o Argentum</translation>\n'
        f'<translation id="{other}">Configurações</translation>\n'
    )
    assert branding.rebrand_grd_file(grd, dry_run=False) == {}


def test_branding_file_keeps_unknown_keys(tmp_path: Path) -> None:
    path = tmp_path / "chrome/app/theme/chromium/BRANDING"
    path.parent.mkdir(parents=True)
    path.write_text("COMPANY_FULLNAME=The Chromium Authors\nMAC_TEAM_ID=\nPRODUCT_FULLNAME=Chromium\n", encoding="utf-8")
    branding.apply_branding_file(tmp_path, dry_run=False)
    assert path.read_text(encoding="utf-8") == (
        "COMPANY_FULLNAME=Argentum\nMAC_TEAM_ID=\nPRODUCT_FULLNAME=Argentum\n"
    )


def test_profile_directories_on_every_platform(tmp_path: Path) -> None:
    files = {
        "chrome/common/chrome_paths_linux.cc": 'std::string data_dir_basename = "chromium";',
        "chrome/common/chrome_paths_mac.mm": 'product_dir_name = "Chromium";',
        "chrome/install_static/chromium_install_modes.h": (
            'inline constexpr wchar_t kProductPathName[] = L"Chromium";\n.direct_launch_url_scheme = "chromium",\n'
        ),
    }
    for rel, text in files.items():
        (tmp_path / rel).parent.mkdir(parents=True, exist_ok=True)
        (tmp_path / rel).write_text(text, encoding="utf-8")
    branding.apply_platform_paths(tmp_path, dry_run=False)
    for rel, text in files.items():
        expected = text.replace("Chromium", "Argentum").replace("chromium", "argentum")
        assert (tmp_path / rel).read_text(encoding="utf-8") == expected


def test_source_patches_are_idempotent_and_fail_on_missing_anchors(tmp_path: Path) -> None:
    path = tmp_path / "a.cc"
    path.write_text("one\ntwo\n", encoding="utf-8")
    pairs = (("one\n", "one\nextra\n"),)
    branding.patch_source_file(path, pairs, dry_run=False)
    branding.patch_source_file(path, pairs, dry_run=False)
    assert path.read_text(encoding="utf-8") == "one\nextra\ntwo\n"
    with pytest.raises(RuntimeError, match="anchor not found"):
        branding.patch_source_file(path, (("gone", "new"),), dry_run=False)
    with pytest.raises(FileNotFoundError):
        branding.patch_source_file(tmp_path / "missing.cc", pairs, dry_run=False)


def test_symbolic_icon_scales_to_other_canvases() -> None:
    commands = [("M", (12.0, 6.0)), ("C", (0.0, 0.0, 3.0, 3.0, 24.0, 24.0)), ("Z", ())]
    assert branding.transform_svg_path(commands, 40, 40, 0, -960, decimals=0) == "M 480 -720 C 0 -960 120 -840 960 0 Z"
    icon = branding.emit_chromium_vector_icon(commands, 15).splitlines()
    assert "CANVAS_DIMENSIONS, 15," in icon
    assert icon[-3:] == ["MOVE_TO, 7.5f, 3.75f,", "CUBIC_TO, 0, 0, 1.88f, 1.88f, 15, 15,", "CLOSE"]
    with pytest.raises(ValueError, match="end with CLOSE"):
        branding.emit_chromium_vector_icon(commands[:-1], 15)


def test_repository_symbolic_icon_parses() -> None:
    commands = branding.parse_symbolic_svg_commands(branding.default_symbolic_svg_path())
    assert commands[0][0] == "M" and commands[-1][0] == "Z"
    assert all(0 <= value <= 24 for _, args in commands for value in args)


def test_group_paths_must_match_exactly() -> None:
    text = '<g id="x"><path fill="red" d="M 0 0"/></g><g id="y"><path d="M 1 1"/></g>'
    label = Path("icons.ts")
    updated = branding.replace_group_paths(text, '<g id="x">', "M 9 9", expected_count=1, file_label=label)
    assert updated == text.replace("M 0 0", "M 9 9")
    with pytest.raises(RuntimeError, match="Expected 2"):
        branding.replace_group_paths(text, '<g id="x">', "M 9 9", expected_count=2, file_label=label)


@pytest.mark.usefixtures("fake_rasterizer")
def test_ico_and_icns_containers(tmp_path: Path) -> None:
    ico, icns = tmp_path / "a.ico", tmp_path / "a.icns"
    branding.build_ico("fake", tmp_path / "a.svg", ico)
    data = ico.read_bytes()
    assert struct.unpack("<HHH", data[:6]) == (0, 1, len(branding.ICO_SIZES))
    for i, size in enumerate(branding.ICO_SIZES):
        width, height, _, _, _, bpp, length, offset = struct.unpack("<BBBBHHII", data[6 + 16 * i : 22 + 16 * i])
        assert (width or 256, height or 256, bpp) == (size, size, 32)
        assert data[offset : offset + length] == _fake_png(size, size)

    branding.build_icns("fake", tmp_path / "a.svg", icns)
    data = icns.read_bytes()
    assert data[:8] == b"icns" + struct.pack(">I", len(data))
    pos = 8
    for size, fourcc in branding.ICNS_TYPES:
        length = struct.unpack(">I", data[pos + 4 : pos + 8])[0]
        assert data[pos : pos + 4] == fourcc
        assert data[pos + 8 : pos + length] == _fake_png(size, size)
        pos += length
    assert pos == len(data)


@pytest.mark.usefixtures("fake_rasterizer")
def test_only_chromium_product_icons_are_replaced(tmp_path: Path, monkeypatch: pytest.MonkeyPatch) -> None:
    monkeypatch.setattr(branding, "apply_symbolic_icons", lambda *_args: None)
    theme = tmp_path / "chrome/app/theme"
    original = b"!"
    files = {
        "chromium/product_logo_16.png": (16, 16, True),
        "default_100_percent/chromium/product_logo_32.png": (32, 32, True),
        "google_chrome/product_logo_16.png": (16, 16, False),
        "chromium/product_logo_name_22.png": (22, 22, False),
        "chromium/product_logo_wide.png": (64, 16, False),
    }
    for rel, (width, height, _) in files.items():
        (theme / rel).parent.mkdir(parents=True, exist_ok=True)
        (theme / rel).write_bytes(_fake_png(width, height) + original)
    branding.apply_to_chromium_src(
        "fake", tmp_path / "a.svg", tmp_path / "s.svg", tmp_path, dry_run=False, apply_text=False
    )
    for rel, (_, _, replaced) in files.items():
        assert (theme / rel).read_bytes().endswith(original) is not replaced, rel
