#!/usr/bin/env -S uv run python
"""Install or verify tracked Git hooks in `.githooks/` for Argentum."""

from __future__ import annotations

import argparse
import os
import stat
import subprocess
import sys
from pathlib import Path

from squash_common import repo_root

HOOK_NAMES = ("pre-commit", "pre-merge-commit", "pre-push")


def _is_executable(path: Path) -> bool:
    return path.is_file() and bool(path.stat().st_mode & (stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH))


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--check", action="store_true", help="Verify hooks are installed and executable without modifying config")
    args = parser.parse_args()

    root = repo_root()
    hooks_dir = root / ".githooks"

    if args.check:
        res = subprocess.run(
            ["git", "config", "--get", "core.hooksPath"],
            cwd=root,
            capture_output=True,
            text=True,
            check=False,
        )
        configured = res.stdout.strip()
        if res.returncode != 0 or Path(configured) != Path(".githooks"):
            print(
                f"ERROR: core.hooksPath is {configured!r} (expected '.githooks'). Run: uv run ./scripts/install_git_hooks.py",
                file=sys.stderr,
            )
            return 1
        for name in HOOK_NAMES:
            hp = hooks_dir / name
            if not _is_executable(hp):
                print(f"ERROR: Hook is missing or not executable: {hp}", file=sys.stderr)
                return 1
        print("Git hooks installed and executable (.githooks/).")
        return 0

    for name in HOOK_NAMES:
        hp = hooks_dir / name
        if not hp.is_file():
            print(f"ERROR: Missing tracked hook file: {hp}", file=sys.stderr)
            return 1
        mode = hp.stat().st_mode
        os.chmod(hp, mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)

    subprocess.run(["git", "config", "--local", "core.hooksPath", ".githooks"], cwd=root, check=True)
    print("Configured git core.hooksPath=.githooks and verified executable permissions.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
