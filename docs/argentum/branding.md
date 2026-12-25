# Branding

Visual identity assets, product naming, and build integration workflow for Argentum.

## Assets

- [`assets/branding/argentum-logo.svg`](../../assets/branding/argentum-logo.svg) — Canonical `512×512` transparent vector logo.
- [`assets/branding/argentum-symbolic.svg`](../../assets/branding/argentum-symbolic.svg) — Canonical `24×24` monochrome symbolic silhouette used in Settings, WebUI, and native vector icons.
- [`scripts/apply_branding.py`](../../scripts/apply_branding.py) — Exports PNG, `.ico`, and `.icns` icon sets and injects Argentum icons, monochrome symbolic silhouettes, `BRANDING` metadata, localized Grit strings, `argentum://` URL scheme rewriting, and Linux/macOS/Windows profile directory naming into an unpacked Chromium source tree.

## Color Palette

- **Platinum Silver**: `#EEF3F8`, `#C5CFD9`, `#A2AEBB`.
- **Graphite**: `#454D58`, `#262C34`.
- **Ice-Blue Accent**: `#E3F7FF`, `#87D6FF`.

## Applying Branding to a Build

1. **Export standalone icon PNGs, ICO, and ICNS (optional)**:

   ```sh
   uv run ./scripts/apply_branding.py --export-dir build/icons
   ```

2. **Apply Argentum icons and text branding to an unpacked source tree** (run after applying patches and before `gn gen`):

   ```sh
   uv run ./scripts/apply_branding.py --src build/src
   ```

## Exceptions

- **Rectangular wordmark assets (`product_logo_name_*.png`)**: Intentionally skipped by `scripts/apply_branding.py` because the canonical logo is a square emblem; only square icons, Windows `chromium.ico`, and macOS `app.icns`/`document.icns` are replaced.
- **Chromium attribution and `ChromiumOS` strings**: `IDS_VERSION_UI_LICENSE*` link text to the Chromium open-source project, `ChromiumOS` labels, and `The Argentum and Chromium Authors` copyright credit are preserved when rebranding Grit strings.
- **Internal `chrome://` WebUI compatibility**: User-facing internal URLs rewrite to and display as `argentum://`, while `chrome://` remains accepted and used internally for WebUI CSP, resource loads, and extension compatibility.
- **Selective icon or text branding**: Pass `--skip-icons` or `--skip-text` to `scripts/apply_branding.py --src` when re-applying only one layer.
- **Missing rasterizer**: Install ImageMagick (`magick`) or `librsvg` (`rsvg-convert`) before running icon export or `--src` icon replacement.

## Build Pipeline

Query [building.md](building.md) for the Chromium source preparation and compilation pipeline.
