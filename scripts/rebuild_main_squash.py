#!/usr/bin/env -S uv run python
"""Deterministically rebuild `main` as one squashed commit per registered feature branch."""

from __future__ import annotations

import argparse
import sys
import tempfile
from pathlib import Path

from squash_common import (
    SquashBranchEntry,
    SquashError,
    current_checkout,
    ensure_clean_worktree,
    ephemeral_git_env,
    find_unabsorbed_main_commits,
    is_ancestor,
    load_squash_registry,
    merge_base,
    repo_root,
    resolve_branch_ref,
    restack_branches,
    rev_list,
    rev_parse,
    run_git,
    tree_oid,
)


def _commit_message(root: Path, commit_oid: str) -> str:
    return run_git(root, ["show", "-s", "--format=%B", commit_oid]).stdout.strip()


def _synthesize_message(root: Path, entry: SquashBranchEntry, parent_ref: str, branch_oid: str) -> str:
    subjects = [
        line.strip()
        for line in run_git(root, ["log", "--reverse", "--format=- %s", f"{parent_ref}..{branch_oid}"]).stdout.splitlines()
        if line.strip()
    ]
    header = f"squash({entry.branch}): {entry.title}"
    if not subjects:
        return header
    return header + "\n\n" + "\n".join(subjects)


def rebuild_main_squash(
    root: Path,
    *,
    restack: bool = False,
    dry_run: bool = False,
    discard_unregistered_main: bool = False,
    regenerate_messages: bool = False,
) -> list[tuple[str, str]]:
    """Rebuild `main` on `master` with 1 squashed commit per registered branch."""
    registry = load_squash_registry(root)
    master_oid = rev_parse(root, "refs/heads/master")
    main_oid = resolve_branch_ref(root, "main")

    branch_oids: dict[str, str] = {}
    for entry in registry:
        oid = resolve_branch_ref(root, entry.branch)
        if oid is None:
            raise SquashError(f"Missing local branch refs/heads/{entry.branch}")
        branch_oids[entry.branch] = oid

    top_oid = branch_oids[registry[-1].branch]
    if main_oid is not None and not discard_unregistered_main:
        unabsorbed = find_unabsorbed_main_commits(root, master_oid, main_oid, top_oid, len(registry))
        if unabsorbed:
            raise SquashError(
                "Refusing to overwrite main: found unabsorbed commit(s) not present on feature branches:\n  "
                + "\n  ".join(unabsorbed)
                + "\nCherry-pick them onto the owning feature branch first, or pass --discard-unregistered-main."
            )

    if restack and not dry_run:
        restack_branches(root, registry, base_ref="master")
        for entry in registry:
            branch_oids[entry.branch] = rev_parse(root, f"refs/heads/{entry.branch}")

    # Verify linear ancestry & non-empty tree delta
    prev_oid = master_oid
    for entry in registry:
        b_oid = branch_oids[entry.branch]
        if not is_ancestor(root, prev_oid, b_oid):
            raise SquashError(
                f"Branch {entry.branch} ({b_oid[:8]}) is not rebased onto predecessor ({prev_oid[:8]}). "
                "Re-run with --restack."
            )
        if tree_oid(root, prev_oid) == tree_oid(root, b_oid):
            raise SquashError(f"Branch {entry.branch} produces an empty tree diff above {prev_oid[:8]}")
        prev_oid = b_oid

    existing_main_commits: list[str] = []
    if main_oid is not None:
        mb = merge_base(root, master_oid, main_oid)
        existing_main_commits = rev_list(root, "--reverse", f"{mb}..{main_oid}")

    messages: list[str] = []
    prev_ref = master_oid
    for idx, entry in enumerate(registry):
        b_oid = branch_oids[entry.branch]
        if not regenerate_messages and idx < len(existing_main_commits):
            messages.append(_commit_message(root, existing_main_commits[idx]))
        else:
            messages.append(_synthesize_message(root, entry, prev_ref, b_oid))
        prev_ref = b_oid

    created: list[tuple[str, str]] = []
    with tempfile.TemporaryDirectory() as tmp_obj:
        env = ephemeral_git_env(root, Path(tmp_obj)) if dry_run else None
        parent = master_oid
        for entry, msg in zip(registry, messages):
            b_tree = tree_oid(root, branch_oids[entry.branch], env=env)
            commit_args = ["commit-tree", b_tree, "-p", parent, "-m", msg]
            new_oid = run_git(root, commit_args, env=env).stdout.strip()
            created.append((entry.branch, new_oid))
            parent = new_oid

        if dry_run:
            return created

    new_main_oid = created[-1][1]
    cur_branch, _ = current_checkout(root)
    if cur_branch == "main":
        ensure_clean_worktree(root)
        run_git(root, ["reset", "--hard", new_main_oid])
    else:
        run_git(root, ["update-ref", "-m", "rebuild_main_squash", "refs/heads/main", new_main_oid])

    return created


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--restack", action="store_true", help="Cascade-rebase feature branches onto master first")
    parser.add_argument("--dry-run", action="store_true", help="Simulate squashed commits without updating main")
    parser.add_argument(
        "--discard-unregistered-main",
        action="store_true",
        help="Allow discarding extra commits on main not present on feature branches",
    )
    parser.add_argument(
        "--regenerate-messages",
        action="store_true",
        help="Synthesize fresh commit messages instead of reusing existing main messages",
    )
    args = parser.parse_args()

    root = repo_root()
    try:
        created = rebuild_main_squash(
            root,
            restack=args.restack,
            dry_run=args.dry_run,
            discard_unregistered_main=args.discard_unregistered_main,
            regenerate_messages=args.regenerate_messages,
        )
    except SquashError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1

    prefix = "[DRY-RUN] " if args.dry_run else ""
    print(f"{prefix}Built {len(created)} squashed commit(s) on master:")
    for branch, oid in created:
        print(f"  {oid[:8]} <- {branch}")

    if not args.dry_run:
        res = __import__("subprocess").run(
            ["uv", "run", str(root / "scripts" / "check_squash_stack.py")],
            cwd=root,
            check=False,
        )
        return res.returncode
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
