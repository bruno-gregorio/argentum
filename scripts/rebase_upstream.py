#!/usr/bin/env -S uv run python
"""Sync `master` with upstream ungoogled-chromium, cascade-rebase feature branches, and rebuild `main`."""

from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path

from rebuild_main_squash import rebuild_main_squash
from squash_common import (
    SquashError,
    current_checkout,
    ensure_clean_worktree,
    find_unabsorbed_main_commits,
    is_ancestor,
    load_squash_registry,
    repo_root,
    resolve_branch_ref,
    restack_branches,
    rev_list,
    rev_parse,
    rollback_refs,
    run_git,
    try_rev_parse,
)

DEFAULT_UPSTREAM_URL = "https://github.com/ungoogled-software/ungoogled-chromium.git"


def _ensure_remote(root: Path, remote_name: str, remote_url: str, *, allow_add: bool) -> None:
    res = run_git(root, ["remote", "get-url", remote_name], check=False)
    if res.returncode == 0:
        return
    if not allow_add:
        raise SquashError(f"Remote {remote_name!r} does not exist and --no-fetch was set")
    print(f"Adding remote {remote_name} -> {remote_url}")
    run_git(root, ["remote", "add", remote_name, remote_url])


def _read_version_at(root: Path, ref: str) -> str:
    ver = run_git(root, ["show", f"{ref}:chromium_version.txt"], check=False).stdout.strip()
    rev = run_git(root, ["show", f"{ref}:revision.txt"], check=False).stdout.strip()
    return f"{ver}-{rev}" if ver and rev else "unknown"


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--upstream-remote", default="upstream", help="Upstream git remote name (default: upstream)")
    parser.add_argument("--upstream-url", default=DEFAULT_UPSTREAM_URL, help="Upstream git URL if remote is missing")
    parser.add_argument("--upstream-branch", default="master", help="Upstream branch name (default: master)")
    parser.add_argument("--onto", help="Explicit target ref/OID instead of <upstream-remote>/<upstream-branch>")
    parser.add_argument("--no-fetch", action="store_true", help="Skip git fetch")
    parser.add_argument("--dry-run", action="store_true", help="Simulate rebase without moving any local branches")
    parser.add_argument("--no-rollback", action="store_true", help="Keep repository state on unexpected conflict")
    args = parser.parse_args()

    root = repo_root()
    try:
        ensure_clean_worktree(root)
        registry = load_squash_registry(root)

        old_master = rev_parse(root, "refs/heads/master")
        main_oid = resolve_branch_ref(root, "main")
        top_oid = resolve_branch_ref(root, registry[-1].branch)
        if top_oid is None:
            raise SquashError(f"Missing local branch refs/heads/{registry[-1].branch}")
        if main_oid is not None:
            unabsorbed = find_unabsorbed_main_commits(root, old_master, main_oid, top_oid, len(registry))
            if unabsorbed:
                raise SquashError(
                    "main contains unabsorbed commit(s) not on feature branches:\n  "
                    + "\n  ".join(unabsorbed)
                    + "\nCherry-pick them onto the owning feature branch before rebasing."
                )

        if not args.no_fetch:
            _ensure_remote(root, args.upstream_remote, args.upstream_url, allow_add=True)
            print(f"Fetching {args.upstream_remote}/{args.upstream_branch}...")
            run_git(root, ["fetch", args.upstream_remote, args.upstream_branch])

        target_ref = args.onto or f"refs/remotes/{args.upstream_remote}/{args.upstream_branch}"
        target_master = try_rev_parse(root, target_ref)
        if target_master is None:
            raise SquashError(f"Target upstream ref not found: {target_ref}")

        if not is_ancestor(root, old_master, target_master):
            raise SquashError(
                f"master ({old_master[:8]}) cannot fast-forward to {target_ref} ({target_master[:8]})"
            )

        ahead_commits = rev_list(root, "--oneline", f"{old_master}..{target_master}")
        old_ver = _read_version_at(root, old_master)
        new_ver = _read_version_at(root, target_master)
        print(f"master: {old_master[:8]} ({old_ver}) -> {target_master[:8]} ({new_ver}), {len(ahead_commits)} new commit(s)")
        for line in ahead_commits[:20]:
            print(f"  {line}")
        if len(ahead_commits) > 20:
            print(f"  ... and {len(ahead_commits) - 20} more")

        if args.dry_run:
            res = subprocess.run(
                [
                    "uv",
                    "run",
                    str(root / "scripts" / "check_squash_stack.py"),
                    "--base",
                    target_master,
                    "--skip-main-parity",
                ],
                cwd=root,
                check=False,
            )
            return res.returncode

        orig_branch, orig_head = current_checkout(root)
        snapshot: dict[str, str] = {"master": old_master}
        if main_oid is not None:
            snapshot["main"] = main_oid
        for entry in registry:
            b_oid = resolve_branch_ref(root, entry.branch)
            if b_oid is None:
                raise SquashError(f"Missing local branch refs/heads/{entry.branch}")
            snapshot[entry.branch] = b_oid

        try:
            if old_master != target_master:
                if orig_branch == "master":
                    run_git(root, ["merge", "--ff-only", target_master])
                else:
                    run_git(root, ["update-ref", "-m", "rebase_upstream: ff master", "refs/heads/master", target_master])

            restack_branches(
                root,
                registry,
                base_ref="master",
                old_base_oid=old_master,
                auto_resolve_overrides=True,
                rollback_on_error=not args.no_rollback,
            )

            rebuild_main_squash(root, restack=False, dry_run=False)
        except Exception:
            if not args.no_rollback:
                rollback_refs(root, snapshot, orig_branch, orig_head)
            raise

        check_res = subprocess.run(
            ["uv", "run", str(root / "scripts" / "check_squash_stack.py")],
            cwd=root,
            check=False,
        )
        if check_res.returncode != 0:
            return check_res.returncode

        val_res = subprocess.run(
            ["uv", "run", str(root / "devutils" / "validate_config.py")],
            cwd=root,
            check=False,
        )
        if val_res.returncode != 0:
            return val_res.returncode

        branch_list = " ".join(["master", "main", *(e.branch for e in registry)])
        print("\nUpstream rebase complete. To publish atomically (not pushed automatically):")
        print(f"  git push --atomic --force-with-lease origin {branch_list}")
        return 0
    except SquashError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
