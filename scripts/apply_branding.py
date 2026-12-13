#!/usr/bin/env python3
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
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"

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


def detect_rasterizer() -> str:
    if shutil.which("magick"):
        return "magick"
    if shutil.which("rsvg-convert"):
        return "rsvg-convert"
    raise RuntimeError(
        "No SVG rasterizer found. Install ImageMagick ('magick') or librsvg ('rsvg-convert')."
    )


def png_dimensions(path: Path) -> tuple[int, int]:
    with path.open("rb") as f:
        header = f.read(24)
    if len(header) < 24 or header[:8] != PNG_SIGNATURE:
        raise ValueError(f"Not a valid PNG file: {path}")
    return struct.unpack(">II", header[16:24])


def rasterize_png(backend: str, svg_path: Path, width: int, height: int, out_path: Path) -> None:
    out_path.parent.mkdir(parents=True, exist_ok=True)
    if backend == "magick":
        cmd = [
            "magick",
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
    if backend != "magick":
        raise RuntimeError("Creating multi-size .ico requires ImageMagick ('magick').")
    out_ico.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory() as tmpdir:
        tmp = Path(tmpdir)
        pngs = []
        for size in ICO_SIZES:
            p = tmp / f"icon_{size}.png"
            rasterize_png(backend, svg_path, size, size, p)
            pngs.append(str(p))
        subprocess.run(["magick", *pngs, str(out_ico)], check=True)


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
    elif backend == "magick":
        build_ico(backend, svg_path, out_ico)
        print(f"exported multi-size ICO -> {out_ico}")
    else:
        print("skipping .ico export ('magick' not available)", file=sys.stderr)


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


def apply_linux_paths(src_dir: Path, dry_run: bool) -> None:
    paths_file = src_dir / "chrome" / "common" / "chrome_paths_linux.cc"
    if not paths_file.is_file():
        print(f"warning: Linux paths file not found: {paths_file}", file=sys.stderr)
        return

    text = paths_file.read_text(encoding="utf-8")
    old = 'std::string data_dir_basename = "chromium";'
    new = 'std::string data_dir_basename = "argentum";'
    if old in text:
        if dry_run:
            print(f"[dry-run] update profile dir -> {paths_file}")
        else:
            paths_file.write_text(text.replace(old, new, 1), encoding="utf-8")
            print(f"updated profile dir -> {paths_file}")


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


def apply_text_branding(src_dir: Path, dry_run: bool) -> None:
    apply_branding_file(src_dir, dry_run)
    apply_linux_paths(src_dir, dry_run)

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

        if replaced == 0:
            print(f"warning: no matching Chromium product icons found under {theme_root}", file=sys.stderr)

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
        help="Skip product name, Grit string, and profile path rebranding on --src",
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
    needs_icons = bool(args.export_dir or (args.src and not args.skip_icons))
    if needs_icons and not svg_path.is_file():
        print(f"error: SVG file not found: {svg_path}", file=sys.stderr)
        return 1

    backend = "dry-run" if args.dry_run else (detect_rasterizer() if needs_icons else None)

    if args.export_dir:
        export_icons(backend, svg_path, args.export_dir, args.dry_run)
    if args.src:
        apply_to_chromium_src(
            backend,
            svg_path,
            args.src,
            args.dry_run,
            apply_icons=not args.skip_icons,
            apply_text=not args.skip_text,
        )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
