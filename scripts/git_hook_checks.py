#!/usr/bin/env -S uv run python
"""Git hook enforcement for squash-only `main`, pure `master`, stack conflict checks, and Chromium patch checks."""

from __future__ import annotations

import argparse
import os
import subprocess
import sys
import tempfile
from pathlib import Path

from patch_checks import validate_patches_at_git_tree
from squash_common import (
    SquashBranchEntry,
    SquashError,
    ephemeral_git_env,
    is_ancestor,
    is_argentum_override,
    is_intentionally_removed,
    is_upstream_owned,
    load_squash_registry,
    merge_base,
    parse_squash_registry,
    repo_root,
    resolve_branch_ref,
    rev_parse,
    run_git,
    tree_oid,
    try_rev_parse,
)

_CONFLICT_MARKER_RE = r"^(<{7} |={7}$|>{7} )"
_ZERO_OID = "0" * 40


def detect_target_branch(root: Path) -> tuple[str | None, bool]:
    """Return `(branch_name, in_rebase)` accounting for detached HEAD during `git rebase`."""
    git_dir = Path(run_git(root, ["rev-parse", "--path-format=absolute", "--git-dir"]).stdout.strip())
    for rebase_dir in ("rebase-merge", "rebase-apply"):
        head_name = git_dir / rebase_dir / "head-name"
        if head_name.is_file():
            raw = head_name.read_text(encoding="utf-8").strip()
            if raw.startswith("refs/heads/"):
                raw = raw[len("refs/heads/") :]
            return (raw or None), True

    res = run_git(root, ["symbolic-ref", "--quiet", "--short", "HEAD"], check=False)
    if res.returncode == 0:
        return res.stdout.strip(), False
    return None, False


def _fork_base_for(root: Path, prev_name: str | None, tip_oid: str, prev_oid: str) -> str:
    if is_ancestor(root, prev_oid, tip_oid):
        return prev_oid
    if prev_name:
        fp_res = run_git(root, ["merge-base", "--fork-point", prev_name, tip_oid], check=False)
        fp = fp_res.stdout.strip()
        if fp_res.returncode == 0 and fp and is_ancestor(root, fp, tip_oid):
            return fp
    return merge_base(root, prev_oid, tip_oid)


def _parse_merge_tree_conflicts(output: str) -> list[str]:
    lines = output.splitlines()
    conflicts: list[str] = []
    for line in lines[1:]:
        if not line.strip():
            break
        conflicts.append(line.strip())
    return conflicts


def _resolve_registry_for_commit(root: Path, staged_tree: str, env: dict[str, str]) -> list[SquashBranchEntry]:
    registry = load_squash_registry(root)
    show_res = run_git(root, ["show", f"{staged_tree}:docs/argentum/rebasing.md"], env=env, check=False)
    if show_res.returncode == 0:
        try:
            staged_reg = parse_squash_registry(show_res.stdout)
            if len(staged_reg) > len(registry) and [e.branch for e in registry] == [
                e.branch for e in staged_reg[: len(registry)]
            ]:
                return staged_reg
        except SquashError:
            pass
    return registry


def _run_pre_commit(root: Path) -> int:
    branch_name, in_rebase = detect_target_branch(root)

    if branch_name == "main":
        print(
            "ERROR: Direct commits to 'main' are forbidden.\n"
            "  'main' may only contain 1 squashed commit per registered feature branch above 'master'.\n"
            "  Commit your changes on the owning feature branch and run:\n"
            "    uv run ./scripts/rebuild_main_squash.py --restack",
            file=sys.stderr,
        )
        return 1

    if branch_name == "master":
        print(
            "ERROR: Direct commits to 'master' are forbidden.\n"
            "  'master' is a strict mirror of upstream ungoogled-chromium.\n"
            "  Sync upstream changes with:\n"
            "    uv run ./scripts/rebase_upstream.py",
            file=sys.stderr,
        )
        return 1

    unmerged = [
        line.strip()
        for line in run_git(root, ["diff", "--cached", "--name-only", "--diff-filter=U"]).stdout.splitlines()
        if line.strip()
    ]
    if unmerged:
        print(f"ERROR: Staged index has unresolved merge conflicts: {', '.join(unmerged)}", file=sys.stderr)
        return 1

    marker_res = run_git(root, ["grep", "--cached", "-n", "-I", "-E", _CONFLICT_MARKER_RE], check=False)
    if marker_res.returncode == 0 and marker_res.stdout.strip():
        sample = "\n  ".join(marker_res.stdout.strip().splitlines()[:5])
        print(f"ERROR: Conflict markers found in staged changes:\n  {sample}", file=sys.stderr)
        return 1

    if os.environ.get("ARGENTUM_ALLOW_UPSTREAM_EDITS") != "1":
        diff_args = ["diff", "--cached", "--name-only"]
        if try_rev_parse(root, "HEAD") is not None:
            diff_args.append("HEAD")
        staged_files = [p.strip() for p in run_git(root, diff_args).stdout.splitlines() if p.strip()]
        bad_upstream = [p for p in staged_files if is_upstream_owned(p)]
        if bad_upstream:
            print(
                f"ERROR: Staged commit modifies upstream-owned path(s): {', '.join(bad_upstream)}\n"
                "  Place Argentum changes in additive paths (or set ARGENTUM_ALLOW_UPSTREAM_EDITS=1 if intentional).",
                file=sys.stderr,
            )
            return 1

    master_oid = try_rev_parse(root, "refs/heads/master")
    if master_oid is None:
        return 0

    with tempfile.TemporaryDirectory() as tmp_obj:
        env = ephemeral_git_env(root, Path(tmp_obj))
        staged_tree = run_git(root, ["write-tree"], env=env).stdout.strip()

        if in_rebase:
            _, patch_failures = validate_patches_at_git_tree(root, staged_tree, env=env)
            if patch_failures:
                details = "\n  ".join(f"{lbl}: {msg}" for lbl, msg in patch_failures)
                print(f"ERROR: Patch validation failed during rebase on {branch_name}:\n  {details}", file=sys.stderr)
                return 1
            return 0

        head_oid = try_rev_parse(root, "HEAD") or master_oid
        cand_commit = run_git(
            root,
            ["commit-tree", staged_tree, "-p", head_oid, "-m", "pre-commit simulation"],
            env=env,
        ).stdout.strip()

        registry = _resolve_registry_for_commit(root, staged_tree, env)

        # Simulate squashing the entire registered stack onto master with `branch_name` replaced by `cand_commit`
        sim_commit = master_oid
        prev_oid = master_oid
        prev_name: str | None = "master"
        seen_current_in_stack = False

        for entry in registry:
            if entry.branch == branch_name:
                seen_current_in_stack = True
                target_oid = cand_commit
                fork_base = _fork_base_for(root, prev_name, head_oid, prev_oid)
                next_prev_oid = resolve_branch_ref(root, entry.branch) or head_oid
            else:
                b_oid = resolve_branch_ref(root, entry.branch)
                if b_oid is None:
                    # Newly added branch in rebasing.md not created locally yet
                    continue
                target_oid = b_oid
                fork_base = _fork_base_for(root, prev_name, b_oid, prev_oid)
                next_prev_oid = b_oid

            mt = run_git(
                root,
                [
                    "merge-tree",
                    "--write-tree",
                    "--messages",
                    "--name-only",
                    f"--merge-base={fork_base}",
                    sim_commit,
                    target_oid,
                ],
                env=env,
                check=False,
            )
            if mt.returncode != 0:
                conflicts = _parse_merge_tree_conflicts(mt.stdout)
                conflict_str = ", ".join(conflicts) if conflicts else mt.stdout.strip()
                if entry.branch == branch_name:
                    print(
                        f"ERROR: Staged commit on '{branch_name}' conflicts with predecessor '{prev_name}' on: {conflict_str}",
                        file=sys.stderr,
                    )
                else:
                    print(
                        f"ERROR: Staged commit on '{branch_name or 'HEAD'}' causes a merge/squash conflict in "
                        f"downstream branch '{entry.branch}' on: {conflict_str}",
                        file=sys.stderr,
                    )
                return 1

            merged_tree = mt.stdout.splitlines()[0].strip()
            sim_commit = run_git(
                root,
                ["commit-tree", merged_tree, "-p", sim_commit, "-m", f"sim: {entry.branch}"],
                env=env,
            ).stdout.strip()
            prev_oid = next_prev_oid
            prev_name = entry.branch

        # If committing on an unregistered scratch branch, verify it also merges cleanly onto the top of the stack
        if not seen_current_in_stack and branch_name is not None:
            fork_base = merge_base(root, prev_oid, head_oid)
            mt = run_git(
                root,
                [
                    "merge-tree",
                    "--write-tree",
                    "--messages",
                    "--name-only",
                    f"--merge-base={fork_base}",
                    sim_commit,
                    cand_commit,
                ],
                env=env,
                check=False,
            )
            if mt.returncode != 0:
                conflicts = _parse_merge_tree_conflicts(mt.stdout)
                conflict_str = ", ".join(conflicts) if conflicts else mt.stdout.strip()
                print(
                    f"ERROR: Staged commit on '{branch_name}' conflicts with stack tip '{prev_name}' on: {conflict_str}",
                    file=sys.stderr,
                )
                return 1
            merged_tree = mt.stdout.splitlines()[0].strip()
            sim_commit = run_git(
                root,
                ["commit-tree", merged_tree, "-p", sim_commit, "-m", f"sim: {branch_name}"],
                env=env,
            ).stdout.strip()

        # Validate all Chromium & Argentum patches on the simulated full stack tree
        sim_tree = tree_oid(root, sim_commit, env=env)
        _, patch_failures = validate_patches_at_git_tree(root, sim_tree, env=env)
        if patch_failures:
            details = "\n  ".join(f"{lbl}: {msg}" for lbl, msg in patch_failures)
            print(f"ERROR: Chromium/Argentum patch conflict detected:\n  {details}", file=sys.stderr)
            return 1

    return 0


def _run_pre_merge_commit(root: Path) -> int:
    branch_name, _ = detect_target_branch(root)
    if branch_name == "main":
        print(
            "ERROR: Merging directly into 'main' is forbidden.\n"
            "  'main' is rebuilt deterministically from squashed feature branches via:\n"
            "    uv run ./scripts/rebuild_main_squash.py --restack",
            file=sys.stderr,
        )
        return 1
    if branch_name == "master":
        print(
            "ERROR: Merge commits on 'master' are forbidden; use fast-forward only via:\n"
            "    uv run ./scripts/rebase_upstream.py",
            file=sys.stderr,
        )
        return 1

    try:
        reg_branches = {e.branch for e in load_squash_registry(root)}
    except SquashError:
        reg_branches = set()

    if branch_name in reg_branches:
        print(
            f"ERROR: Merge commits are forbidden on registered feature branch '{branch_name}'.\n"
            "  Keep feature-branch history linear using 'git rebase' or 'uv run ./scripts/rebuild_main_squash.py --restack'.",
            file=sys.stderr,
        )
        return 1

    return 0


def _run_pre_push(root: Path) -> int:
    lines = [line.strip() for line in sys.stdin.read().splitlines() if line.strip()]
    if not lines:
        return 0

    try:
        registry = load_squash_registry(root)
        reg_names = {e.branch for e in registry}
    except SquashError:
        reg_names = set()

    pushing_protected = False
    pushing_main = False

    for line in lines:
        parts = line.split()
        if len(parts) != 4:
            continue
        _, local_oid, remote_ref, _ = parts
        if local_oid == _ZERO_OID:
            continue
        if remote_ref == "refs/heads/main":
            pushing_protected = True
            pushing_main = True
            if local_oid != rev_parse(root, "refs/heads/main"):
                print("ERROR: Only refs/heads/main matching the squashed stack may be pushed to main.", file=sys.stderr)
                return 1
        elif remote_ref == "refs/heads/master":
            pushing_protected = True
            if local_oid != rev_parse(root, "refs/heads/master"):
                print("ERROR: Only fast-forwarded refs/heads/master may be pushed to master.", file=sys.stderr)
                return 1
        elif remote_ref.startswith("refs/heads/") and remote_ref[len("refs/heads/") :] in reg_names:
            pushing_protected = True

    if not pushing_protected:
        return 0

    cmd = ["uv", "run", str(root / "scripts" / "check_squash_stack.py")]
    if not pushing_main:
        cmd.append("--skip-main-parity")

    res = subprocess.run(cmd, cwd=root, check=False)
    return res.returncode


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("hook", choices=("pre-commit", "pre-merge-commit", "pre-push"))
    parser.add_argument("extra", nargs=argparse.REMAINDER)
    args = parser.parse_args()

    root = repo_root()
    try:
        if args.hook == "pre-commit":
            return _run_pre_commit(root)
        if args.hook == "pre-merge-commit":
            return _run_pre_merge_commit(root)
        return _run_pre_push(root)
    except SquashError as exc:
        print(f"ERROR: {exc}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
