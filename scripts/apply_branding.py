#!/usr/bin/env python3
"""Export Argentum icons and inject them into an unpacked Chromium source tree."""

import argparse
import shutil
import struct
import subprocess
import sys
import tempfile
from pathlib import Path

EXPORT_SIZES = (16, 22, 24, 32, 48, 64, 128, 256, 512)
ICO_SIZES = (16, 32, 48, 64, 128, 256)
PNG_SIGNATURE = b"\x89PNG\r\n\x1a\n"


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


def apply_to_chromium_src(backend: str, svg_path: Path, src_dir: Path, dry_run: bool) -> None:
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
    if not svg_path.is_file():
        print(f"error: SVG file not found: {svg_path}", file=sys.stderr)
        return 1

    backend = "dry-run" if args.dry_run else detect_rasterizer()

    if args.export_dir:
        export_icons(backend, svg_path, args.export_dir, args.dry_run)
    if args.src:
        apply_to_chromium_src(backend, svg_path, args.src, args.dry_run)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
