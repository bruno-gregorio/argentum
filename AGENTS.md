# AGENTS.md

Agent instructions for Argentum, a downstream fork of [`ungoogled-chromium`](https://github.com/ungoogled-software/ungoogled-chromium).

## Rebase-First Rules

- Never commit to `master`; it mirrors upstream `ungoogled-chromium`. Work on a topic or feature branch.
- Keep diffs minimal and additive; prefer new files over editing upstream-owned files.
- Do not edit upstream-owned files (`docs/*.md`, `.github/`, `CODEOWNERS`, `LICENSE`, `utils/`, `devutils/`, `patches/core/`, `patches/extra/`, `patches/upstream-fixes/`) unless explicitly requested.
- Only `README.md` and `SUPPORT.md` intentionally override upstream root files.
- Place Argentum docs in `docs/argentum/` and layer future patches/config additively after upstream patches.
- Keep commits small, atomic, and separated by concern so rebasing onto `master` stays clean.

## Base Version

- [`chromium_version.txt`](chromium_version.txt) — Target Chromium version.
- [`revision.txt`](revision.txt) — Upstream `ungoogled-chromium` revision.

## Architecture & Ownership

Query [docs/argentum/architecture.md](docs/argentum/architecture.md) for the full file-ownership boundary between Argentum and upstream paths and the inherited pipeline reference.

## Upstream Rebasing

Query [docs/argentum/rebasing.md](docs/argentum/rebasing.md) when syncing `master` with upstream `ungoogled-chromium`, rebasing Argentum branches, or resolving conflicts on `README.md` and `SUPPORT.md`.

## Validation & Contributing

Query [docs/argentum/contributing.md](docs/argentum/contributing.md) for local validation commands (`validate_config.py`, `check_all_code.sh`, `validate_patches.py`) and PR/branch conventions.

## Branding

Query [docs/argentum/branding.md](docs/argentum/branding.md) for logo assets (`assets/branding/`), palette, and `scripts/apply_branding.py`.

## Markdown & Skill Authoring

Query [.agents/skills/skills-framework/SKILL.md](.agents/skills/skills-framework/SKILL.md) for the entity model and directives governing markdown files in this repository.
