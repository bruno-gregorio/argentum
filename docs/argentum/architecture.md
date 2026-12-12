# Architecture & Layering

Argentum is structured as a downstream layer on top of [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium). Rather than rewriting upstream files across the repository, Argentum isolates its own documentation, configuration, and future changes so upstream updates can be integrated via clean `git rebase` operations.

## Ownership & Rebase Boundary

| Category | Paths | Conflict Surface | Policy |
| --- | --- | --- | --- |
| **Argentum-owned additive paths** | [`AGENTS.md`](../../AGENTS.md), `docs/argentum/` (and future Argentum-specific patches/configs in dedicated additive locations) | Zero upstream conflicts | Freely edited and expanded by Argentum contributors. |
| **Intentionally overridden root files** | [`README.md`](../../README.md), [`SUPPORT.md`](../../SUPPORT.md) | Minimal, predictable conflicts | Kept concise; resolve conflicts in favor of Argentum during rebases (see [Upstream Sync & Rebasing](rebasing.md)). |
| **Upstream-owned paths** | `docs/*.md`, `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`, `utils/`, `devutils/`, [`pruning.list`](../../pruning.list), [`domain_substitution.list`](../../domain_substitution.list), [`domain_regex.list`](../../domain_regex.list), [`downloads.ini`](../../downloads.ini), [`chromium_version.txt`](../../chromium_version.txt), [`revision.txt`](../../revision.txt), `.github/`, [`CODEOWNERS`](../../CODEOWNERS), [`LICENSE`](../../LICENSE) | Must stay syncable with upstream | Keep untouched whenever possible so upstream Chromium bumps fast-forward or rebase cleanly. |

## Inherited Build & Patch Pipeline

Argentum inherits `ungoogled-chromium`'s source preparation and patching pipeline:

1. **Metadata & Config**: [`chromium_version.txt`](../../chromium_version.txt), [`revision.txt`](../../revision.txt), [`downloads.ini`](../../downloads.ini), and [`flags.gn`](../../flags.gn) define the Chromium version, archive sources, and GN build arguments.
2. **Binary Pruning**: `utils/prune_binaries.py` removes pre-built binaries listed in [`pruning.list`](../../pruning.list).
3. **Patch Application**: `utils/patches.py` applies GNU Quilt-compatible unified diffs from `patches/` in the order specified by [`patches/series`](../../patches/series).
4. **Domain Substitution**: `utils/domain_substitution.py` rewrites matched domains using [`domain_regex.list`](../../domain_regex.list) and [`domain_substitution.list`](../../domain_substitution.list) to block unintended requests to Google web services.
5. **Build Generation & Compilation**: Chromium's `gn` and `ninja` build the browser using the configured flags.

For detailed technical specifications of the upstream config files, source file processors, and patch categories (`core/`, `extra/`), see [Upstream Design](../design.md).
