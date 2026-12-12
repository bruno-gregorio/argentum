#!/usr/bin/env -S uv run python
"""Export Argentum icons and inject them into an unpacked Chromium source tree."""

import argparse
import hashlib
import re
import shutil
import struct
import subprocess
import sys
import tempfile
import xml.etree.ElementTree as ET
from pathlib import Path

EXPORT_SIZES = (16, 22, 24, 32, 48, 64, 128, 256, 512)
ICO_SIZES = (16, 32, 48, 64, 128, 256)
ICNS_TYPES = (
    (16, b"icp4"),
    (32, b"icp5"),
    (64, b"icp6"),
    (128, b"ic07"),
    (256, b"ic08"),
    (512, b"ic09"),
    (1024, b"ic10"),
)
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"

SVG_CMD_RE = re.compile(r"[MCZ]|-?\d+(?:\.\d+)?")
SVG_PATH_RE = re.compile(r'<path\b[^>]*\bd="([^"]*)"[^>]*/?>', re.DOTALL)

CHROMIUM_WORD_RE = re.compile(r"\bChromium\b(?!OS)")
PH_SPLIT_RE = re.compile(r"(<ph\b[^>]*?(?:/>|>.*?</ph>))", re.DOTALL)
MESSAGE_RE = re.compile(r"<message\b([^>]*?)(?<!/)>(.*?)</message>", re.DOTALL)
TRANSLATION_RE = re.compile(r"<translation\b([^>]*?)(?<!/)>(.*?)</translation>", re.DOTALL)
ATTR_NAME_RE = re.compile(r'\bname="([^"]*)"')
ATTR_MEANING_RE = re.compile(r'\bmeaning="([^"]*)"')
ATTR_ID_RE = re.compile(r'\bid="([^"]*)"')

BRANDING_OVERRIDES = {
    "COMPANY_FULLNAME": "Argentum",
    "COMPANY_SHORTNAME": "Argentum",
    "PRODUCT_FULLNAME": "Argentum",
    "PRODUCT_SHORTNAME": "Argentum",
    "PRODUCT_INSTALLER_FULLNAME": "Argentum Installer",
    "PRODUCT_INSTALLER_SHORTNAME": "Argentum Installer",
    "COPYRIGHT": "Copyright @LASTCHANGE_YEAR@ The Argentum and Chromium Authors. All rights reserved.",
    "MAC_BUNDLE_ID": "org.argentum.Argentum",
}

GRIT_BUNDLES = (
    (
        (
            "chrome/app/chromium_strings.grd",
            "chrome/app/settings_chromium_strings.grdp",
        ),
        "chrome/app/resources/chromium_strings_*.xtb",
    ),
    (
        ("components/components_chromium_strings.grd",),
        "components/strings/components_chromium_strings_*.xtb",
    ),
    (
        ("extensions/strings/extensions_chromium_strings.grdp",),
        "extensions/strings/extensions_strings_*.xtb",
    ),
)


def default_svg_path() -> Path:
    return Path(__file__).resolve().parent.parent / "assets" / "branding" / "argentum-logo.svg"


def default_symbolic_svg_path() -> Path:
    return Path(__file__).resolve().parent.parent / "assets" / "branding" / "argentum-symbolic.svg"


SvgCmd = tuple[str, tuple[float, ...]]


def parse_symbolic_svg_commands(symbolic_svg_path: Path) -> list[SvgCmd]:
    """Parse M/C/Z commands from the canonical 24x24 symbolic SVG."""
    root = ET.fromstring(symbolic_svg_path.read_text(encoding="utf-8"))
    path_d: str | None = None
    for el in root.iter():
        if el.tag.endswith("path") and "d" in el.attrib:
            path_d = el.attrib["d"]
            break
    if not path_d:
        raise ValueError(f"No <path d=...> found in {symbolic_svg_path}")

    tokens = SVG_CMD_RE.findall(path_d)
    commands: list[SvgCmd] = []
    i = 0
    while i < len(tokens):
        cmd = tokens[i]
        if cmd == "M":
            commands.append(("M", (float(tokens[i + 1]), float(tokens[i + 2]))))
            i += 3
        elif cmd == "C":
            coords = tuple(float(tokens[i + j]) for j in range(1, 7))
            commands.append(("C", coords))
            i += 7
        elif cmd == "Z":
            commands.append(("Z", ()))
            i += 1
        else:
            raise ValueError(f"Unsupported SVG path command {cmd!r} in {symbolic_svg_path}")
    return commands


def _fmt_num(val: float, decimals: int) -> str:
    s = f"{val:.{decimals}f}"
    if "." in s:
        s = s.rstrip("0").rstrip(".")
    return "0" if s == "-0" else s


def transform_svg_path(
    commands: list[SvgCmd],
    scale_x: float,
    scale_y: float,
    tx: float = 0.0,
    ty: float = 0.0,
    decimals: int = 2,
) -> str:
    """Project 24x24 M/C/Z path commands into another SVG coordinate space."""
    parts: list[str] = []
    for cmd, args in commands:
        if cmd == "M":
            parts.append(f"M {_fmt_num(args[0] * scale_x + tx, decimals)} {_fmt_num(args[1] * scale_y + ty, decimals)}")
        elif cmd == "C":
            pts = [
                _fmt_num(args[k] * (scale_x if k % 2 == 0 else scale_y) + (tx if k % 2 == 0 else ty), decimals)
                for k in range(6)
            ]
            parts.append("C " + " ".join(pts))
        elif cmd == "Z":
            parts.append("Z")
    return " ".join(parts)


def emit_chromium_vector_icon(commands: list[SvgCmd], canvas_size: int) -> str:
    """Emit a Chromium .icon vector icon file scaled from the 24x24 canonical paths."""
    scale = canvas_size / 24.0

    def fmt_f(val: float) -> str:
        s = _fmt_num(val * scale, 2)
        return f"{s}f" if "." in s else s

    lines = [
        "// Copyright 2026 The Argentum Authors",
        "// Use of this source code is governed by a BSD-style license that can be",
        "// found in the LICENSE file.",
        "",
        f"CANVAS_DIMENSIONS, {canvas_size},",
        "FILL_RULE_NONZERO,",
    ]
    body_lines: list[str] = []
    for cmd, args in commands:
        if cmd == "M":
            body_lines.append(f"MOVE_TO, {fmt_f(args[0])}, {fmt_f(args[1])},")
        elif cmd == "C":
            pts = ", ".join(fmt_f(a) for a in args)
            body_lines.append(f"CUBIC_TO, {pts},")
        elif cmd == "Z":
            body_lines.append("CLOSE,")

    if not body_lines or body_lines[-1] != "CLOSE,":
        raise ValueError("Expected vector icon commands to end with CLOSE")
    body_lines[-1] = "CLOSE"
    lines.extend(body_lines)
    return "\n".join(lines) + "\n"


def replace_group_paths(
    text: str,
    group_pattern: str,
    new_path_d: str,
    *,
    expected_count: int,
    file_label: Path,
) -> str:
    """Replace the <path d="..."> inside all matching <g ...> blocks."""
    group_re = re.compile(rf"({group_pattern})(.*?)(</g>)", re.DOTALL)
    matches = list(group_re.finditer(text))
    if len(matches) != expected_count:
        raise RuntimeError(
            f"Expected {expected_count} match(es) for {group_pattern!r} in {file_label}, found {len(matches)}"
        )

    def repl_group(m: re.Match[str]) -> str:
        header, body, footer = m.group(1), m.group(2), m.group(3)
        body_updated, count = SVG_PATH_RE.subn(
            lambda pm: re.sub(r'\bd="[^"]*"', f'd="{new_path_d}"', pm.group(0), count=1),
            body,
            count=1,
        )
        if count != 1:
            raise RuntimeError(f"Expected 1 <path> inside {group_pattern!r} in {file_label}, found {count}")
        return header + body_updated + footer

    return group_re.sub(repl_group, text)


def write_if_changed(path: Path, new_text: str, dry_run: bool, label: str) -> None:
    if not path.is_file():
        raise FileNotFoundError(f"Expected branding target not found: {path}")
    old_text = path.read_text(encoding="utf-8")
    if old_text == new_text:
        return
    if dry_run:
        print(f"[dry-run] {label} -> {path}")
    else:
        path.write_text(new_text, encoding="utf-8")
        print(f"{label} -> {path}")


def apply_symbolic_icons(symbolic_svg_path: Path, src_dir: Path, dry_run: bool) -> None:
    """Inject monochrome Argentum silhouette into WebUI iconsets, SVGs, and native .icon files."""
    commands = parse_symbolic_svg_commands(symbolic_svg_path)
    path_24 = transform_svg_path(commands, 1.0, 1.0)
    path_24_full = transform_svg_path(commands, 1.12, 1.12, -1.44, -1.44)
    path_960 = transform_svg_path(commands, 40.0, 40.0, 0.0, -960.0, decimals=0)
    path_20 = transform_svg_path(commands, 20.0 / 24.0, 20.0 / 24.0)
    path_16 = transform_svg_path(commands, 16.0 / 24.0, 16.0 / 24.0)

    # 1. ui/webui/resources/cr_elements/icons.html.ts (24x24 & 0 -960 960 960)
    cr_icons = src_dir / "ui" / "webui" / "resources" / "cr_elements" / "icons.html.ts"
    text = cr_icons.read_text(encoding="utf-8")
    text = replace_group_paths(
        text, r'<g id="chrome-product">', path_24, expected_count=1, file_label=cr_icons
    )
    text = replace_group_paths(
        text,
        r'<g id="chrome-product" viewBox="0 -960 960 960">',
        path_960,
        expected_count=1,
        file_label=cr_icons,
    )
    write_if_changed(cr_icons, text, dry_run, "update symbolic cr-elements icons")

    # 2. chrome/browser/resources/settings/icons.html.ts (20x20, rounded and legacy iconsets)
    settings_icons = src_dir / "chrome" / "browser" / "resources" / "settings" / "icons.html.ts"
    text = replace_group_paths(
        settings_icons.read_text(encoding="utf-8"),
        r'<g id="chrome-product">',
        path_20,
        expected_count=2,
        file_label=settings_icons,
    )
    write_if_changed(settings_icons, text, dry_run, "update symbolic settings icons")

    # 3. chrome/browser/resources/webui_toolbar/icons.ts (24x24)
    toolbar_icons = src_dir / "chrome" / "browser" / "resources" / "webui_toolbar" / "icons.ts"
    text = replace_group_paths(
        toolbar_icons.read_text(encoding="utf-8"),
        r'<g id="chrome_product" viewBox="0 0 24 24">',
        path_24,
        expected_count=1,
        file_label=toolbar_icons,
    )
    write_if_changed(toolbar_icons, text, dry_run, "update symbolic webui_toolbar icon")

    # 4. chrome/browser/resources/webui_browser/icons.html.ts (16x16, both iconsets)
    browser_icons = src_dir / "chrome" / "browser" / "resources" / "webui_browser" / "icons.html.ts"
    text = replace_group_paths(
        browser_icons.read_text(encoding="utf-8"),
        r'<g id="chrome-product" viewBox="0 0 16 16">',
        path_16,
        expected_count=2,
        file_label=browser_icons,
    )
    write_if_changed(browser_icons, text, dry_run, "update symbolic webui_browser icons")

    # 5. cr_components/searchbox/icons/chrome_product_cr23*.svg (16x16)
    searchbox_dir = src_dir / "ui" / "webui" / "resources" / "cr_components" / "searchbox" / "icons"
    write_if_changed(
        searchbox_dir / "chrome_product_cr23.svg",
        f'<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" viewBox="0 0 16 16"><path d="{path_16}"/></svg>\n',
        dry_run,
        "update symbolic searchbox cr23 icon",
    )
    write_if_changed(
        searchbox_dir / "chrome_product_cr23_old.svg",
        f'<svg xmlns="http://www.w3.org/2000/svg" width="16" height="16" fill="none" viewBox="0 0 16 16"><path fill="#000" d="{path_16}"/></svg>\n',
        dry_run,
        "update symbolic searchbox legacy icon",
    )

    # 6-10. Dark WebUI toolbar/drawer logo and native Chromium .icon vector icons
    write_if_changed(
        src_dir / "ui" / "webui" / "resources" / "images" / "chrome_logo_dark.svg",
        f'<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="none"><path fill="#fff" d="{path_24_full}"/></svg>\n',
        dry_run,
        "update dark WebUI toolbar logo (chrome_logo_dark.svg)",
    )

    vector_icon_targets = (
        ("components/omnibox/browser/vector_icons/chrome_product.icon", 24),
        ("components/omnibox/browser/vector_icons/product_chrome_refresh_old.icon", 15),
        ("chrome/app/vector_icons/chrome_product.icon", 16),
        ("components/vector_icons/chromium/product.icon", 24),
    )
    for rel_path, dim in vector_icon_targets:
        write_if_changed(
            src_dir / rel_path,
            emit_chromium_vector_icon(commands, dim),
            dry_run,
            f"update vector icon ({dim}dp)",
        )


def detect_rasterizer() -> str:
    for tool in ("magick", "rsvg-convert", "convert"):
        if shutil.which(tool):
            return tool
    raise RuntimeError(
        "No SVG rasterizer found. Install ImageMagick ('magick'/'convert') or librsvg ('rsvg-convert')."
    )


def detect_ico_tool() -> str | None:
    for tool in ("magick", "convert"):
        if shutil.which(tool):
            return tool
    return None


def png_dimensions(path: Path) -> tuple[int, int]:
    with path.open("rb") as f:
        header = f.read(24)
    if len(header) < 24 or header[:8] != PNG_SIGNATURE:
        raise ValueError(f"Not a valid PNG file: {path}")
    return struct.unpack(">II", header[16:24])


def rasterize_png(backend: str, svg_path: Path, width: int, height: int, out_path: Path) -> None:
    out_path.parent.mkdir(parents=True, exist_ok=True)
    if backend in ("magick", "convert"):
        cmd = [
            backend,
            "-background",
            "none",
            str(svg_path),
            "-resize",
            f"{width}x{height}!",
            f"PNG32:{out_path}",
        ]
    else:
        cmd = [
            "rsvg-convert",
            "-w",
            str(width),
            "-h",
            str(height),
            "-o",
            str(out_path),
            str(svg_path),
        ]
    subprocess.run(cmd, check=True)


def build_ico(backend: str, svg_path: Path, out_ico: Path) -> None:
    """Create a multi-resolution Windows .ico file from svg_path."""
    out_ico.parent.mkdir(parents=True, exist_ok=True)
    ico_tool = detect_ico_tool()
    with tempfile.TemporaryDirectory() as tmpdir:
        tmp = Path(tmpdir)
        pngs: list[tuple[int, Path]] = []
        for size in ICO_SIZES:
            p = tmp / f"icon_{size}.png"
            rasterize_png(backend, svg_path, size, size, p)
            pngs.append((size, p))
        if ico_tool:
            subprocess.run([ico_tool, *(str(p) for _, p in pngs), str(out_ico)], check=True)
            return

        # Pure-Python PNG-in-ICO fallback when ImageMagick is unavailable.
        payloads = [(size, p.read_bytes()) for size, p in pngs]
        header = struct.pack("<HHH", 0, 1, len(payloads))
        offset = 6 + 16 * len(payloads)
        entries = bytearray()
        body = bytearray()
        for size, data in payloads:
            dim = 0 if size >= 256 else size
            entries.extend(struct.pack("<BBBBHHII", dim, dim, 0, 0, 1, 32, len(data), offset))
            body.extend(data)
            offset += len(data)
        out_ico.write_bytes(header + bytes(entries) + bytes(body))


def build_icns(backend: str, svg_path: Path, out_icns: Path) -> None:
    """Create a multi-resolution macOS .icns container from svg_path without external tools."""
    out_icns.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as tmpdir:
        tmp = Path(tmpdir)
        chunks = bytearray()
        for size, fourcc in ICNS_TYPES:
            p = tmp / f"icon_{size}.png"
            rasterize_png(backend, svg_path, size, size, p)
            data = p.read_bytes()
            chunks.extend(fourcc)
            chunks.extend(struct.pack(">I", 8 + len(data)))
            chunks.extend(data)
        header = b"icns" + struct.pack(">I", 8 + len(chunks))
        out_icns.write_bytes(header + bytes(chunks))


def export_icons(backend: str, svg_path: Path, export_dir: Path, dry_run: bool) -> None:
    for size in EXPORT_SIZES:
        out_png = export_dir / f"argentum-logo-{size}.png"
        if dry_run:
            print(f"[dry-run] export {size}x{size} -> {out_png}")
        else:
            rasterize_png(backend, svg_path, size, size, out_png)
            print(f"exported {size}x{size} -> {out_png}")

    out_ico = export_dir / "argentum-logo.ico"
    if dry_run:
        print(f"[dry-run] export multi-size ICO -> {out_ico}")
    else:
        build_ico(backend, svg_path, out_ico)
        print(f"exported multi-size ICO -> {out_ico}")

    out_icns = export_dir / "argentum-logo.icns"
    if dry_run:
        print(f"[dry-run] export multi-size ICNS -> {out_icns}")
    else:
        build_icns(backend, svg_path, out_icns)
        print(f"exported multi-size ICNS -> {out_icns}")


def is_chromium_theme_file(path: Path, theme_root: Path) -> bool:
    rel_parts = path.relative_to(theme_root).parts
    if "google_chrome" in rel_parts:
        return False
    return "chromium" in rel_parts


def grit_fingerprint(text: str) -> int:
    fp = int(hashlib.md5(text.encode("utf-8")).hexdigest()[:16], 16)
    if fp & 0x8000000000000000:
        fp = -((~fp & 0xFFFFFFFFFFFFFFFF) + 1)
    return fp


def grit_message_id(presentable: str, meaning: str = "") -> str:
    fp = grit_fingerprint(presentable)
    if meaning:
        fp2 = grit_fingerprint(meaning)
        fp = fp2 + (fp << 1) + (1 if fp < 0 else 0)
    return str(fp & 0x7FFFFFFFFFFFFFFF)


def message_presentable_text(body: str) -> str:
    el = ET.fromstring(f"<message>{body}</message>")
    parts: list[str] = []
    if el.text:
        parts.append(el.text)
    for child in el:
        if child.tag == "ph":
            parts.append(child.attrib["name"].upper())
        if child.tail:
            parts.append(child.tail)
    return "".join(parts).strip()


def transform_message_body(body: str, msg_name: str) -> str:
    parts = PH_SPLIT_RE.split(body)
    in_chromium_link = False
    out: list[str] = []

    for idx, part in enumerate(parts):
        if idx % 2 == 1:
            ph_name_match = ATTR_NAME_RE.search(part)
            ph_name = ph_name_match.group(1) if ph_name_match else ""
            if ph_name == "BEGIN_LINK_CHROMIUM":
                in_chromium_link = True
            elif ph_name == "END_LINK_CHROMIUM":
                in_chromium_link = False
            out.append(part)
            continue

        if msg_name == "IDS_ABOUT_VERSION_COMPANY_NAME":
            out.append(part.replace("The Chromium Authors", "Argentum"))
        elif msg_name == "IDS_ABOUT_VERSION_COPYRIGHT":
            if "Argentum" not in part:
                out.append(part.replace("The Chromium Authors", "The Argentum and Chromium Authors"))
            else:
                out.append(part)
        elif msg_name in ("IDS_VERSION_UI_LICENSE", "IDS_VERSION_UI_LICENSE_CHROMIUM"):
            if in_chromium_link:
                out.append(part)
            else:
                out.append(CHROMIUM_WORD_RE.sub("Argentum", part))
        else:
            out.append(CHROMIUM_WORD_RE.sub("Argentum", part))

    return "".join(out)


def apply_branding_file(src_dir: Path, dry_run: bool) -> None:
    branding_path = src_dir / "chrome" / "app" / "theme" / "chromium" / "BRANDING"
    if not branding_path.is_file():
        print(f"warning: BRANDING file not found: {branding_path}", file=sys.stderr)
        return

    lines = branding_path.read_text(encoding="utf-8").splitlines(keepends=True)
    new_lines: list[str] = []
    changed = False
    for line in lines:
        stripped = line.rstrip("\r\n")
        eol = line[len(stripped):]
        key, sep, _ = stripped.partition("=")
        if sep and key in BRANDING_OVERRIDES:
            replacement = f"{key}={BRANDING_OVERRIDES[key]}{eol}"
            if replacement != line:
                changed = True
            new_lines.append(replacement)
        else:
            new_lines.append(line)

    if changed:
        if dry_run:
            print(f"[dry-run] update BRANDING -> {branding_path}")
        else:
            branding_path.write_text("".join(new_lines), encoding="utf-8")
            print(f"updated BRANDING -> {branding_path}")


def _replace_pairs_in_file(
    path: Path,
    pairs: tuple[tuple[str, str], ...],
    dry_run: bool,
    label: str,
) -> None:
    if not path.is_file():
        print(f"warning: platform paths file not found: {path}", file=sys.stderr)
        return

    text = path.read_text(encoding="utf-8")
    updated = text
    for old, new in pairs:
        if old in updated:
            updated = updated.replace(old, new, 1)

    if updated != text:
        if dry_run:
            print(f"[dry-run] {label} -> {path}")
        else:
            path.write_text(updated, encoding="utf-8")
            print(f"{label} -> {path}")


def apply_platform_paths(src_dir: Path, dry_run: bool) -> None:
    """Update default user-data/install product directory names across Linux, macOS, and Windows."""
    _replace_pairs_in_file(
        src_dir / "chrome" / "common" / "chrome_paths_linux.cc",
        (('std::string data_dir_basename = "chromium";', 'std::string data_dir_basename = "argentum";'),),
        dry_run,
        "update Linux profile dir",
    )
    _replace_pairs_in_file(
        src_dir / "chrome" / "common" / "chrome_paths_mac.mm",
        (('product_dir_name = "Chromium";', 'product_dir_name = "Argentum";'),),
        dry_run,
        "update macOS profile dir",
    )
    _replace_pairs_in_file(
        src_dir / "chrome" / "install_static" / "chromium_install_modes.h",
        (
            ('inline constexpr wchar_t kProductPathName[] = L"Chromium";', 'inline constexpr wchar_t kProductPathName[] = L"Argentum";'),
            ('.base_app_name = L"Chromium",', '.base_app_name = L"Argentum",'),
            ('.base_app_id = L"Chromium",', '.base_app_id = L"Argentum",'),
            ('.browser_prog_id_prefix = L"ChromiumHTM",', '.browser_prog_id_prefix = L"ArgentumHTM",'),
            ('L"Chromium HTML Document",', 'L"Argentum HTML Document",'),
            ('.direct_launch_url_scheme = "chromium",', '.direct_launch_url_scheme = "argentum",'),
            ('.pdf_prog_id_prefix = L"ChromiumPDF",', '.pdf_prog_id_prefix = L"ArgentumPDF",'),
            ('L"Chromium PDF Document",', 'L"Argentum PDF Document",'),
        ),
        dry_run,
        "update Windows install modes",
    )


def apply_linux_paths(src_dir: Path, dry_run: bool) -> None:
    """Backwards-compatible alias delegating to apply_platform_paths."""
    apply_platform_paths(src_dir, dry_run)


def rebrand_grd_file(grd_path: Path, dry_run: bool) -> dict[str, tuple[str, str]]:
    text = grd_path.read_text(encoding="utf-8")
    id_map: dict[str, tuple[str, str]] = {}
    changed = False

    def repl(match: re.Match[str]) -> str:
        nonlocal changed
        attrs, body = match.group(1), match.group(2)
        name_m = ATTR_NAME_RE.search(attrs)
        if not name_m:
            return match.group(0)
        msg_name = name_m.group(1)
        meaning_m = ATTR_MEANING_RE.search(attrs)
        meaning = meaning_m.group(1) if meaning_m else ""

        new_body = transform_message_body(body, msg_name)
        if new_body == body:
            return match.group(0)

        changed = True
        old_id = grit_message_id(message_presentable_text(body), meaning)
        new_id = grit_message_id(message_presentable_text(new_body), meaning)
        id_map[old_id] = (new_id, msg_name)
        return f"<message{attrs}>{new_body}</message>"

    updated = MESSAGE_RE.sub(repl, text)
    if changed:
        if dry_run:
            print(f"[dry-run] rebrand Grit messages -> {grd_path}")
        else:
            grd_path.write_text(updated, encoding="utf-8")
            print(f"rebranded Grit messages -> {grd_path}")
    return id_map


def rebrand_xtb_file(xtb_path: Path, id_map: dict[str, tuple[str, str]], dry_run: bool) -> None:
    if not id_map:
        return
    text = xtb_path.read_text(encoding="utf-8")
    changed = False

    def repl(match: re.Match[str]) -> str:
        nonlocal changed
        attrs, body = match.group(1), match.group(2)
        id_m = ATTR_ID_RE.search(attrs)
        if not id_m:
            return match.group(0)
        old_id = id_m.group(1)
        if old_id not in id_map:
            return match.group(0)
        new_id, msg_name = id_map[old_id]
        new_attrs = ATTR_ID_RE.sub(f'id="{new_id}"', attrs, count=1)
        new_body = transform_message_body(body, msg_name)
        if new_attrs != attrs or new_body != body:
            changed = True
        return f"<translation{new_attrs}>{new_body}</translation>"

    updated = TRANSLATION_RE.sub(repl, text)
    if changed and not dry_run:
        xtb_path.write_text(updated, encoding="utf-8")


def patch_source_file(path: Path, replacements: tuple[tuple[str, str], ...], dry_run: bool) -> None:
    """Apply exact, idempotent, fail-fast source code substitutions."""
    if not path.is_file():
        raise FileNotFoundError(f"Expected source file not found: {path}")
    text = path.read_text(encoding="utf-8")
    updated = text
    for old, new in replacements:
        if new in updated:
            continue
        if old not in updated:
            raise RuntimeError(f"Branding anchor not found in {path}: {old[:120]!r}")
        updated = updated.replace(old, new, 1)

    if updated != text:
        if dry_run:
            print(f"[dry-run] patch URL scheme -> {path}")
        else:
            path.write_text(updated, encoding="utf-8")
            print(f"patched URL scheme -> {path}")


def apply_url_scheme_branding(src_dir: Path, dry_run: bool) -> None:
    """Wire argentum:// internal URL alias and display rewriting while preserving chrome:// internals."""
    file_patches: tuple[tuple[str, tuple[tuple[str, str], ...]], ...] = (
        (
            "chrome/common/chrome_content_client.cc",
            (
                (
                    "    chrome::kChromeNativeScheme,        chrome::kChromeSearchScheme,\n",
                    '    chrome::kChromeNativeScheme,        chrome::kChromeSearchScheme,\n    "argentum",\n',
                ),
            ),
        ),
        (
            "chrome/browser/profiles/profile_io_data.cc",
            (
                (
                    "      content::kChromeUIScheme,\n",
                    '      content::kChromeUIScheme,\n      "argentum",\n',
                ),
            ),
        ),
        (
            "components/url_formatter/url_fixer.cc",
            (
                (
                    'const char kChromeUIScheme[] = "chrome";\n',
                    'const char kChromeUIScheme[] = "chrome";\nconst char kArgentumScheme[] = "argentum";\n',
                ),
                (
                    "          (url::IsStandard(scheme) || scheme == url::kAboutScheme ||\n"
                    "           scheme == kChromeUIScheme || scheme == url::kFileScheme)) {",
                    "          (url::IsStandard(scheme) || scheme == url::kAboutScheme ||\n"
                    "           scheme == kChromeUIScheme || scheme == kArgentumScheme ||\n"
                    "           scheme == url::kFileScheme)) {",
                ),
                (
                    "  if ((scheme != url::kAboutScheme) && (scheme != kChromeUIScheme) &&\n"
                    "      (scheme != kDevToolsScheme) && !url::IsStandard(scheme)) {",
                    "  if ((scheme != url::kAboutScheme) && (scheme != kChromeUIScheme) &&\n"
                    "      (scheme != kArgentumScheme) && (scheme != kDevToolsScheme) &&\n"
                    "      !url::IsStandard(scheme)) {",
                ),
                (
                    "  bool chrome_url =\n"
                    "      (scheme == url::kAboutScheme) || (scheme == kChromeUIScheme);\n"
                    "  bool devtools_url = (scheme == kDevToolsScheme);\n"
                    "  if (chrome_url || devtools_url || url::IsStandard(scheme)) {\n"
                    "    // Replace the about: scheme with the chrome: scheme.\n"
                    "    std::string url(scheme == url::kAboutScheme ? kChromeUIScheme : scheme);",
                    "  bool chrome_url = (scheme == url::kAboutScheme) ||\n"
                    "                    (scheme == kChromeUIScheme) ||\n"
                    "                    (scheme == kArgentumScheme);\n"
                    "  bool devtools_url = (scheme == kDevToolsScheme);\n"
                    "  if (chrome_url || devtools_url || url::IsStandard(scheme)) {\n"
                    "    // Replace the about: scheme with the argentum: scheme.\n"
                    "    std::string url(scheme == url::kAboutScheme ? kArgentumScheme : scheme);",
                ),
                (
                    "bool IsEquivalentScheme(const std::string& scheme1,\n"
                    "                        const std::string& scheme2) {\n"
                    "  return scheme1 == scheme2 ||\n"
                    "         (scheme1 == url::kAboutScheme && scheme2 == kChromeUIScheme) ||\n"
                    "         (scheme1 == kChromeUIScheme && scheme2 == url::kAboutScheme);\n"
                    "}",
                    "bool IsEquivalentScheme(const std::string& scheme1,\n"
                    "                        const std::string& scheme2) {\n"
                    "  auto is_internal = [](const std::string& s) {\n"
                    "    return s == url::kAboutScheme || s == kChromeUIScheme ||\n"
                    "           s == kArgentumScheme;\n"
                    "  };\n"
                    "  return scheme1 == scheme2 || (is_internal(scheme1) && is_internal(scheme2));\n"
                    "}",
                ),
            ),
        ),
        (
            "chrome/browser/chrome_content_browser_client.cc",
            (
                (
                    "void ChromeContentBrowserClient::BrowserURLHandlerCreated(\n"
                    "    BrowserURLHandler* handler) {\n",
                    "namespace {\n"
                    "bool HandleArgentumSchemeRewrite(GURL* url,\n"
                    "                                 content::BrowserContext* browser_context) {\n"
                    '  if (url->SchemeIs("argentum")) {\n'
                    "    GURL::Replacements replacements;\n"
                    "    replacements.SetSchemeStr(content::kChromeUIScheme);\n"
                    "    *url = url->ReplaceComponents(replacements);\n"
                    "  }\n"
                    "  return false;\n"
                    "}\n"
                    "}  // namespace\n\n"
                    "void ChromeContentBrowserClient::BrowserURLHandlerCreated(\n"
                    "    BrowserURLHandler* handler) {\n"
                    "  handler->AddHandlerPair(&HandleArgentumSchemeRewrite,\n"
                    "                          BrowserURLHandler::null_handler());\n\n",
                ),
                (
                    "bool ChromeContentBrowserClient::HandleWebUI(\n"
                    "    GURL* url,\n"
                    "    content::BrowserContext* browser_context) {\n"
                    "  CHECK(browser_context, base::NotFatalUntil::M163);\n",
                    "bool ChromeContentBrowserClient::HandleWebUI(\n"
                    "    GURL* url,\n"
                    "    content::BrowserContext* browser_context) {\n"
                    "  CHECK(browser_context, base::NotFatalUntil::M163);\n\n"
                    '  if (url->SchemeIs("argentum")) {\n'
                    "    GURL::Replacements replacements;\n"
                    "    replacements.SetSchemeStr(content::kChromeUIScheme);\n"
                    "    *url = url->ReplaceComponents(replacements);\n"
                    "  }\n",
                ),
                (
                    "// static\n"
                    "bool ChromeContentBrowserClient::HandleWebUIReverse(\n"
                    "    GURL* url,\n"
                    "    content::BrowserContext* browser_context) {\n"
                    "#if BUILDFLAG(CHROME_ROOT_STORE_CERT_MANAGEMENT_UI)\n"
                    "  // No need to actually reverse-rewrite the URL, but return true to update the\n"
                    "  // displayed URL when rewriting chrome://settings/certificates to\n"
                    "  // chrome://certificate-manager\n"
                    "  if (url->SchemeIs(content::kChromeUIScheme) &&\n"
                    "      url->host() == chrome::kChromeUICertificateManagerHost) {\n"
                    "    return true;\n"
                    "  }\n"
                    "#endif  // BUILDFLAG(CHROME_ROOT_STORE_CERT_MANAGEMENT_UI)\n\n"
                    "  // No need to actually reverse-rewrite the URL, but return true to update the\n"
                    "  // displayed URL when rewriting chrome://omnibox to\n"
                    "  // chrome://omnibox-internals.\n"
                    "  if (url->SchemeIs(content::kChromeUIScheme) &&\n"
                    "      url->host() == chrome::kChromeUIOmniboxInternalsHost) {\n"
                    "    return true;\n"
                    "  }\n\n"
                    "  // No need to actually reverse-rewrite the URL, but return true to update the\n"
                    "  // displayed URL when rewriting chrome://help to chrome://settings/help.\n"
                    "  return url->SchemeIs(content::kChromeUIScheme) &&\n"
                    "         url->host() == chrome::kChromeUISettingsHost;\n"
                    "}",
                    "// static\n"
                    "bool ChromeContentBrowserClient::HandleWebUIReverse(\n"
                    "    GURL* url,\n"
                    "    content::BrowserContext* browser_context) {\n"
                    "  if (url->SchemeIs(content::kChromeUIScheme)) {\n"
                    "    GURL::Replacements replacements;\n"
                    '    replacements.SetSchemeStr("argentum");\n'
                    "    *url = url->ReplaceComponents(replacements);\n"
                    "    return true;\n"
                    "  }\n"
                    "  return false;\n"
                    "}",
                ),
            ),
        ),
        (
            "chrome/browser/browser_about_handler.cc",
            (
                (
                    "bool HandleNonNavigationAboutURL(const GURL& url,\n"
                    "                                 content::BrowserContext* context) {\n"
                    "  if (!IsNonNavigationAboutUrl(url)) {\n"
                    "    return false;\n"
                    "  }\n\n"
                    "  // TODO(crbug.com/418187845): Remove this check once Android is supported.\n"
                    "  if (context) {\n"
                    "    PolicyBlocklistService* service =\n"
                    "        ChromePolicyBlocklistServiceFactory::GetForProfile(\n"
                    "            Profile::FromBrowserContext(context));\n"
                    "    using URLBlocklistState = policy::URLBlocklist::URLBlocklistState;\n"
                    "    if (service->GetURLBlocklistState(url) ==\n"
                    "        URLBlocklistState::URL_IN_BLOCKLIST) {\n"
                    "      return true;\n"
                    "    }\n"
                    "  }\n\n"
                    "  const std::string spec(url.spec());",
                    "bool HandleNonNavigationAboutURL(const GURL& url,\n"
                    "                                 content::BrowserContext* context) {\n"
                    "  GURL normalized_url = url;\n"
                    '  if (normalized_url.SchemeIs("argentum")) {\n'
                    "    GURL::Replacements replacements;\n"
                    "    replacements.SetSchemeStr(content::kChromeUIScheme);\n"
                    "    normalized_url = normalized_url.ReplaceComponents(replacements);\n"
                    "  }\n\n"
                    "  if (!IsNonNavigationAboutUrl(normalized_url)) {\n"
                    "    return false;\n"
                    "  }\n\n"
                    "  // TODO(crbug.com/418187845): Remove this check once Android is supported.\n"
                    "  if (context) {\n"
                    "    PolicyBlocklistService* service =\n"
                    "        ChromePolicyBlocklistServiceFactory::GetForProfile(\n"
                    "            Profile::FromBrowserContext(context));\n"
                    "    using URLBlocklistState = policy::URLBlocklist::URLBlocklistState;\n"
                    "    if (service->GetURLBlocklistState(normalized_url) ==\n"
                    "        URLBlocklistState::URL_IN_BLOCKLIST) {\n"
                    "      return true;\n"
                    "    }\n"
                    "  }\n\n"
                    "  const std::string spec(normalized_url.spec());",
                ),
            ),
        ),
        (
            "chrome/browser/autocomplete/chrome_autocomplete_provider_client.cc",
            (
                (
                    "std::string\n"
                    "ChromeAutocompleteProviderClient::GetEmbedderRepresentationOfAboutScheme()\n"
                    "    const {\n"
                    "  return content::kChromeUIScheme;\n"
                    "}",
                    "std::string\n"
                    "ChromeAutocompleteProviderClient::GetEmbedderRepresentationOfAboutScheme()\n"
                    "    const {\n"
                    '  return "argentum";\n'
                    "}",
                ),
                (
                    "std::vector<std::u16string>\n"
                    "ChromeAutocompleteProviderClient::GetBuiltinsToProvideAsUserTypes() {\n"
                    "  std::vector<std::u16string> builtins_to_provide;\n"
                    "  builtins_to_provide.push_back(chrome::kChromeUIChromeURLsURL16);\n"
                    "  builtins_to_provide.push_back(chrome::kChromeUIFlagsURL16);\n"
                    "#if !BUILDFLAG(IS_ANDROID)\n"
                    "  builtins_to_provide.push_back(chrome::kChromeUISettingsURL16);\n"
                    "#endif\n"
                    "  builtins_to_provide.push_back(chrome::kChromeUIVersionURL16);\n"
                    "  return builtins_to_provide;\n"
                    "}",
                    "std::vector<std::u16string>\n"
                    "ChromeAutocompleteProviderClient::GetBuiltinsToProvideAsUserTypes() {\n"
                    "  std::vector<std::u16string> builtins_to_provide;\n"
                    '  builtins_to_provide.push_back(u"argentum://chrome-urls");\n'
                    '  builtins_to_provide.push_back(u"argentum://flags");\n'
                    "#if !BUILDFLAG(IS_ANDROID)\n"
                    '  builtins_to_provide.push_back(u"argentum://settings");\n'
                    "#endif\n"
                    '  builtins_to_provide.push_back(u"argentum://version");\n'
                    "  return builtins_to_provide;\n"
                    "}",
                ),
            ),
        ),
        (
            "components/omnibox/browser/builtin_provider.cc",
            (
                (
                    "    if (url.SchemeIs(client_->GetEmbedderRepresentationOfAboutScheme()) &&",
                    "    if ((url.SchemeIs(client_->GetEmbedderRepresentationOfAboutScheme()) ||\n"
                    '         url.SchemeIs("chrome")) &&',
                ),
            ),
        ),
        (
            "chrome/browser/ui/toolbar/chrome_location_bar_model_delegate.cc",
            (
                (
                    "  if (url.SchemeIs(content::kChromeUIScheme)) {",
                    '  if (url.SchemeIs(content::kChromeUIScheme) || url.SchemeIs("argentum")) {',
                ),
                (
                    "    return url.SchemeIs(content::kChromeUIScheme) &&\n"
                    "           url.GetHost() == chrome::kChromeUIContextualTasksHost &&\n"
                    "           base::FeatureList::IsEnabled(contextual_tasks::kContextualTasks);",
                    '    return (url.SchemeIs(content::kChromeUIScheme) || url.SchemeIs("argentum")) &&\n'
                    "           url.GetHost() == chrome::kChromeUIContextualTasksHost &&\n"
                    "           base::FeatureList::IsEnabled(contextual_tasks::kContextualTasks);",
                ),
            ),
        ),
        (
            "chrome/browser/ui/views/location_bar/location_icon_state_helper.cc",
            (
                (
                    "  if (model->GetURL().SchemeIs(content::kChromeUIScheme) ||",
                    "  if (model->GetURL().SchemeIs(content::kChromeUIScheme) ||\n"
                    '      model->GetURL().SchemeIs("argentum") ||',
                ),
                (
                    "  if (url.SchemeIs(content::kChromeUIScheme) ||\n"
                    "      url.SchemeIs(extensions::kExtensionScheme) ||",
                    '  if (url.SchemeIs(content::kChromeUIScheme) || url.SchemeIs("argentum") ||\n'
                    "      url.SchemeIs(extensions::kExtensionScheme) ||",
                ),
            ),
        ),
        (
            "components/page_info/page_info.cc",
            (
                (
                    "  return url.SchemeIs(content::kChromeUIScheme) ||\n"
                    "         url.SchemeIs(content::kChromeDevToolsScheme) ||",
                    '  return url.SchemeIs(content::kChromeUIScheme) || url.SchemeIs("argentum") ||\n'
                    "         url.SchemeIs(content::kChromeDevToolsScheme) ||",
                ),
                (
                    "  DCHECK(!url.SchemeIs(content::kChromeUIScheme) &&\n"
                    "         !url.SchemeIs(content::kChromeDevToolsScheme) &&",
                    '  DCHECK(!url.SchemeIs(content::kChromeUIScheme) && !url.SchemeIs("argentum") &&\n'
                    "         !url.SchemeIs(content::kChromeDevToolsScheme) &&",
                ),
                (
                    "  if (url.SchemeIs(content::kChromeUIScheme) || is_chrome_ui_native_scheme) {",
                    '  if (url.SchemeIs(content::kChromeUIScheme) || url.SchemeIs("argentum") ||\n'
                    "      is_chrome_ui_native_scheme) {",
                ),
            ),
        ),
        (
            "chrome/browser/ui/views/page_info/page_info_bubble_view.cc",
            (
                (
                    "    CHECK(url.SchemeIs(content::kChromeUIScheme));",
                    '    CHECK(url.SchemeIs(content::kChromeUIScheme) || url.SchemeIs("argentum"));',
                ),
            ),
        ),
        (
            "chrome/browser/ui/omnibox/omnibox_context_menu_controller.cc",
            (
                (
                    "         !url.SchemeIs(content::kChromeUIScheme) &&\n"
                    "         !url.SchemeIs(content::kChromeUIUntrustedScheme) &&",
                    '         !url.SchemeIs(content::kChromeUIScheme) && !url.SchemeIs("argentum") &&\n'
                    "         !url.SchemeIs(content::kChromeUIUntrustedScheme) &&",
                ),
            ),
        ),
    )

    for rel_path, replacements in file_patches:
        patch_source_file(src_dir / rel_path, replacements, dry_run)


def apply_text_branding(src_dir: Path, dry_run: bool) -> None:
    apply_branding_file(src_dir, dry_run)
    apply_platform_paths(src_dir, dry_run)
    apply_url_scheme_branding(src_dir, dry_run)

    for grd_rels, xtb_glob in GRIT_BUNDLES:
        bundle_id_map: dict[str, tuple[str, str]] = {}
        for rel in grd_rels:
            grd_path = src_dir / rel
            if not grd_path.is_file():
                print(f"warning: Grit file not found: {grd_path}", file=sys.stderr)
                continue
            bundle_id_map.update(rebrand_grd_file(grd_path, dry_run))

        if not bundle_id_map:
            continue

        xtb_files = sorted(src_dir.glob(xtb_glob))
        if dry_run:
            print(f"[dry-run] remap {len(bundle_id_map)} translation IDs across {len(xtb_files)} files ({xtb_glob})")
        else:
            for xtb_path in xtb_files:
                rebrand_xtb_file(xtb_path, bundle_id_map, dry_run)
            print(f"remapped {len(bundle_id_map)} translation IDs across {len(xtb_files)} files ({xtb_glob})")


def apply_to_chromium_src(
    backend: str | None,
    svg_path: Path,
    symbolic_svg_path: Path,
    src_dir: Path,
    dry_run: bool,
    *,
    apply_icons: bool = True,
    apply_text: bool = True,
) -> None:
    if apply_icons:
        if backend is None:
            raise RuntimeError("Icon branding requested without a rasterizer backend.")
        theme_root = src_dir / "chrome" / "app" / "theme"
        if not theme_root.is_dir():
            raise FileNotFoundError(f"Chromium theme directory not found: {theme_root}")

        replaced = 0
        for png_path in sorted(theme_root.rglob("product_logo*.png")):
            if not is_chromium_theme_file(png_path, theme_root):
                continue
            if "name" in png_path.name:
                continue
            width, height = png_dimensions(png_path)
            if width != height:
                continue
            if dry_run:
                print(f"[dry-run] replace {width}x{height} -> {png_path}")
            else:
                rasterize_png(backend, svg_path, width, height, png_path)
                print(f"replaced {width}x{height} -> {png_path}")
            replaced += 1

        win_ico = theme_root / "chromium" / "win" / "chromium.ico"
        if win_ico.is_file():
            if dry_run:
                print(f"[dry-run] replace ICO -> {win_ico}")
            else:
                build_ico(backend, svg_path, win_ico)
                print(f"replaced ICO -> {win_ico}")
            replaced += 1

        for mac_name in ("app.icns", "document.icns"):
            mac_icns = theme_root / "chromium" / "mac" / mac_name
            if mac_icns.is_file():
                if dry_run:
                    print(f"[dry-run] replace ICNS -> {mac_icns}")
                else:
                    build_icns(backend, svg_path, mac_icns)
                    print(f"replaced ICNS -> {mac_icns}")
                replaced += 1

        product_logo_svg = theme_root / "chromium" / "product_logo.svg"
        if product_logo_svg.is_file():
            write_if_changed(
                product_logo_svg,
                svg_path.read_text(encoding="utf-8"),
                dry_run,
                "replace product_logo.svg",
            )
            replaced += 1

        if replaced == 0:
            print(f"warning: no matching Chromium product icons found under {theme_root}", file=sys.stderr)

        apply_symbolic_icons(symbolic_svg_path, src_dir, dry_run)

    if apply_text:
        apply_text_branding(src_dir, dry_run)


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--svg",
        type=Path,
        default=default_svg_path(),
        help="Path to source SVG logo (default: assets/branding/argentum-logo.svg)",
    )
    parser.add_argument(
        "--symbolic-svg",
        type=Path,
        default=default_symbolic_svg_path(),
        help="Path to monochrome 24x24 symbolic SVG (default: assets/branding/argentum-symbolic.svg)",
    )
    parser.add_argument(
        "--export-dir",
        type=Path,
        help="Export standalone PNG icon set and ICO into this directory",
    )
    parser.add_argument(
        "--src",
        type=Path,
        help="Unpacked Chromium source directory (build/src) to inject branding into",
    )
    parser.add_argument(
        "--skip-icons",
        action="store_true",
        help="Skip icon replacement when applying branding to --src",
    )
    parser.add_argument(
        "--skip-text",
        action="store_true",
        help="Skip product name, Grit string, URL scheme, and profile path rebranding on --src",
    )
    parser.add_argument(
        "--dry-run",
        action="store_true",
        help="Print planned outputs without writing files",
    )
    args = parser.parse_args()
    if not args.export_dir and not args.src:
        parser.error("Specify at least one of --export-dir or --src.")
    return args


def main() -> int:
    args = parse_args()
    svg_path = args.svg.resolve()
    symbolic_svg_path = args.symbolic_svg.resolve()
    needs_icons = bool(args.export_dir or (args.src and not args.skip_icons))
    if needs_icons and not svg_path.is_file():
        print(f"error: SVG file not found: {svg_path}", file=sys.stderr)
        return 1
    if args.src and not args.skip_icons and not symbolic_svg_path.is_file():
        print(f"error: Symbolic SVG file not found: {symbolic_svg_path}", file=sys.stderr)
        return 1

    backend = "dry-run" if args.dry_run else (detect_rasterizer() if needs_icons else None)

    if args.export_dir:
        export_icons(backend, svg_path, args.export_dir, args.dry_run)
    if args.src:
        apply_to_chromium_src(
            backend,
            svg_path,
            symbolic_svg_path,
            args.src,
            args.dry_run,
            apply_icons=not args.skip_icons,
            apply_text=not args.skip_text,
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
