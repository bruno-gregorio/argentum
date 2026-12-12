# Branding

Visual identity assets and icon integration workflow for Argentum.

## Assets

- [`assets/branding/argentum-logo.svg`](../../assets/branding/argentum-logo.svg) — Canonical `512×512` transparent vector logo.
- [`scripts/apply_branding.py`](../../scripts/apply_branding.py) — Exports raster icon sets and injects Argentum icons into an unpacked Chromium source tree.

## Color Palette

- **Platinum Silver**: `#EEF3F8`, `#C5CFD9`, `#A2AEBB`.
- **Graphite**: `#454D58`, `#262C34`.
- **Ice-Blue Accent**: `#E3F7FF`, `#87D6FF`.

## Applying Branding to a Build

1. **Export standalone icon PNGs and ICO (optional)**:

   ```sh
   ./scripts/apply_branding.py --export-dir build/icons
   ```

2. **Replace Chromium product icons in an unpacked source tree** (run after applying patches and before `gn gen`):

   ```sh
   ./scripts/apply_branding.py --src build/src
   ```

## Exceptions

- **Rectangular wordmark assets (`product_logo_name_*.png`)**: Intentionally skipped by `scripts/apply_branding.py` because the canonical logo is a square emblem; only square icons and `chromium.ico` are replaced.
- **Missing rasterizer**: Install ImageMagick (`magick`) or `librsvg` (`rsvg-convert`) before running `scripts/apply_branding.py`.

## Build Pipeline

Query [building.md](building.md) for the Chromium source preparation and compilation pipeline.
