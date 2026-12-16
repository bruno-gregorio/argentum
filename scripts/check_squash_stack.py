#!/usr/bin/env -S uv run python
"""Programmatically verify Argentum squash-stack integrity, patch series, and merge conflicts."""

from __future__ import annotations

import argparse
import sys
import tempfile
from pathlib import Path

from patch_checks import validate_patch_root
from squash_common import (
    SquashBranchEntry,
    SquashError,
    ephemeral_git_env,
    find_unabsorbed_main_commits,
    is_ancestor,
    is_argentum_override,
    is_intentionally_removed,
    is_upstream_owned,
    load_squash_registry,
    merge_base,
    repo_root,
    resolve_branch_ref,
    rev_list,
    rev_parse,
    run_git,
    tree_oid,
    try_rev_parse,
)

_CONFLICT_MARKER_RE = r"^(<{7} |={7}$|>{7} )"


class CheckReport:
    """Accumulates check statuses and diagnostics."""

    def __init__(self) -> None:
        self.failures: list[str] = []

    def ok(self, label: str, detail: str = "") -> None:
        suffix = f" — {detail}" if detail else ""
        print(f"[PASS] {label}{suffix}")

    def warn(self, label: str, detail: str = "") -> None:
        suffix = f" — {detail}" if detail else ""
        print(f"[WARN] {label}{suffix}")

    def fail(self, label: str, detail: str) -> None:
        self.failures.append(f"{label}: {detail}")
        print(f"[FAIL] {label} — {detail}")


def _check_conflict_markers(
    root: Path,
    report: CheckReport,
    refs: list[tuple[str, str]] | None = None,
) -> None:
    if refs is None:
        res = run_git(root, ["grep", "-n", "-I", "-E", _CONFLICT_MARKER_RE], check=False)
        if res.returncode == 0 and res.stdout.strip():
            lines = res.stdout.strip().splitlines()[:10]
            report.fail("Conflict markers (working tree)", "; ".join(lines))
        else:
            report.ok("Conflict markers (working tree)", "no conflict markers found")
        return

    bad: list[str] = []
    for label, ref in refs:
        res = run_git(root, ["grep", "-n", "-I", "-E", _CONFLICT_MARKER_RE, ref], check=False)
        if res.returncode == 0 and res.stdout.strip():
            sample = res.stdout.strip().splitlines()[0]
            bad.append(f"{label}: {sample}")
    if bad:
        report.fail("Conflict markers", "; ".join(bad))
    else:
        report.ok("Conflict markers", f"clean across {len(refs)} refs")


def _check_patches(
    root: Path,
    report: CheckReport,
    *,
    chromium_src: Path | None = None,
    warm_patch_cache: bool = False,
    require_chromium_cache: bool = False,
) -> None:
    passes, failures = validate_patch_root(
        root,
        repo_root_for_cache=root,
        explicit_chromium_src=chromium_src,
        warm_remote=warm_patch_cache,
        require_chromium_cache=require_chromium_cache,
    )
    for label, detail in passes:
        report.ok(label, detail)
    for label, detail in failures:
        report.fail(label, detail)


def _resolve_conflicted_tree_in_index(
    root: Path,
    base_tree_oid: str,
    branch_oid: str,
    conflicts: list[str],
    env: dict[str, str],
) -> str:
    with tempfile.NamedTemporaryFile(prefix="arg_idx_") as tmp_idx:
        idx_env = dict(env)
        idx_env["GIT_INDEX_FILE"] = tmp_idx.name
        Path(tmp_idx.name).unlink(missing_ok=True)
        run_git(root, ["read-tree", base_tree_oid], env=idx_env)
        for path in conflicts:
            blob_res = run_git(root, ["rev-parse", "--verify", "--quiet", f"{branch_oid}:{path}"], env=idx_env, check=False)
            if blob_res.returncode == 0:
                blob = blob_res.stdout.strip()
                mode = run_git(root, ["ls-tree", branch_oid, "--", path], env=idx_env).stdout.split()[0]
                run_git(root, ["update-index", "--add", "--cacheinfo", f"{mode},{blob},{path}"], env=idx_env)
            else:
                run_git(root, ["update-index", "--force-remove", "--", path], env=idx_env)
        return run_git(root, ["write-tree"], env=idx_env).stdout.strip()


def _parse_merge_tree_conflicts(output: str) -> list[str]:
    lines = output.splitlines()
    if not lines:
        return []
    # First line is the tree OID; subsequent lines before the blank line are conflicted paths.
    conflicts: list[str] = []
    for line in lines[1:]:
        if not line.strip():
            break
        conflicts.append(line.strip())
    return conflicts


def _check_branches(
    root: Path,
    report: CheckReport,
    *,
    remote: str | None,
    base_arg: str | None,
    main_arg: str | None,
    skip_main_parity: bool,
    allow_upstream_edits: bool,
) -> None:
    try:
        registry = load_squash_registry(root, remote=remote)
    except SquashError as exc:
        report.fail("Squash registry", str(exc))
        return
    report.ok("Squash registry", f"{len(registry)} branches ({', '.join(e.branch for e in registry)})")

    master_ref = f"refs/remotes/{remote}/master" if remote else "refs/heads/master"
    master_oid = try_rev_parse(root, master_ref)
    if master_oid is None:
        report.fail("Master ref", f"missing {master_ref}")
        return

    base_ref = base_arg or master_ref
    base_oid = try_rev_parse(root, base_ref)
    if base_oid is None:
        report.fail("Base ref", f"missing {base_ref}")
        return

    main_ref = main_arg or (f"refs/remotes/{remote}/main" if remote else "refs/heads/main")
    main_oid = try_rev_parse(root, main_ref)
    if not skip_main_parity and main_oid is None:
        report.fail("Main ref", f"missing {main_ref}")
        return

    branch_oids: dict[str, str] = {}
    missing_branches: list[str] = []
    for entry in registry:
        oid = resolve_branch_ref(root, entry.branch, remote=remote)
        if oid is None:
            missing_branches.append(entry.branch)
        else:
            branch_oids[entry.branch] = oid

    if missing_branches:
        report.fail("Registered branches", f"missing: {', '.join(missing_branches)}")
        return
    report.ok("Registered branches", f"all {len(registry)} branches resolved")

    # Conflict markers across main + registered branches
    refs_to_scan = [(e.branch, branch_oids[e.branch]) for e in registry]
    if main_oid is not None:
        refs_to_scan.insert(0, ("main", main_oid))
    _check_conflict_markers(root, report, refs=refs_to_scan)

    # Upstream purity & ownership checks
    purity_errors: list[str] = []
    for owned_probe in ("AGENTS.md", "argentum", "docs/argentum"):
        if run_git(root, ["ls-tree", "-r", "--name-only", master_oid, "--", owned_probe]).stdout.strip():
            purity_errors.append(f"{master_ref} contains Argentum path {owned_probe}")

    upstream_oid = try_rev_parse(root, "refs/remotes/upstream/master")
    if upstream_oid is not None and not is_ancestor(root, master_oid, upstream_oid):
        purity_errors.append(f"{master_ref} is not an ancestor of upstream/master ({upstream_oid[:8]})")

    top_oid = branch_oids[registry[-1].branch]
    changed_paths = [
        p.strip()
        for p in run_git(root, ["diff", "--name-only", f"{master_oid}..{top_oid}"]).stdout.splitlines()
        if p.strip()
    ]
    if not allow_upstream_edits:
        bad_upstream = [p for p in changed_paths if is_upstream_owned(p)]
        if bad_upstream:
            purity_errors.append(f"upstream-owned files modified on stack: {', '.join(bad_upstream[:10])}")

    if purity_errors:
        report.fail("Upstream purity & ownership", "; ".join(purity_errors))
    else:
        detail = f"{len(changed_paths)} downstream files"
        if upstream_oid is not None:
            ahead = len(rev_list(root, f"{master_oid}..{upstream_oid}"))
            detail += f"; upstream/master ahead by {ahead} commit(s)"
        report.ok("Upstream purity & ownership", detail)

    # Linear ancestry + ephemeral dry-run squash simulation
    ancestry_errors: list[str] = []
    sim_errors: list[str] = []
    sim_warnings: list[str] = []
    simulated_commits: list[tuple[SquashBranchEntry, str]] = []

    with tempfile.TemporaryDirectory() as tmp_obj:
        env = ephemeral_git_env(root, Path(tmp_obj))
        sim_commit = base_oid
        expected_prev = master_oid

        for entry in registry:
            b_oid = branch_oids[entry.branch]
            if is_ancestor(root, expected_prev, b_oid):
                fork_base = expected_prev
            else:
                if base_oid == master_oid:
                    ancestry_errors.append(f"{entry.branch} ({b_oid[:8]}) is not rebased onto predecessor ({expected_prev[:8]})")
                fork_base = merge_base(root, expected_prev, b_oid)

            if not rev_list(root, f"{fork_base}..{b_oid}"):
                ancestry_errors.append(f"{entry.branch} has 0 commits above {fork_base[:8]}")

            mt = run_git(
                root,
                [
                    "merge-tree",
                    "--write-tree",
                    "--messages",
                    "--name-only",
                    f"--merge-base={fork_base}",
                    sim_commit,
                    b_oid,
                ],
                env=env,
                check=False,
            )
            if mt.returncode == 0:
                new_tree = mt.stdout.splitlines()[0].strip()
                sim_commit = run_git(
                    root,
                    ["commit-tree", new_tree, "-p", sim_commit, "-m", f"sim: {entry.branch}"],
                    env=env,
                ).stdout.strip()
                simulated_commits.append((entry, sim_commit))
            else:
                conflicts = _parse_merge_tree_conflicts(mt.stdout)
                can_auto = base_oid != master_oid and conflicts and all(
                    is_argentum_override(p) or is_intentionally_removed(p) for p in conflicts
                )
                if can_auto:
                    sim_warnings.append(f"{entry.branch}: auto-resolvable override/deletion conflicts ({', '.join(conflicts)})")
                    raw_tree = mt.stdout.splitlines()[0].strip()
                    resolved_tree = _resolve_conflicted_tree_in_index(root, raw_tree, b_oid, conflicts, env)
                    sim_commit = run_git(
                        root,
                        ["commit-tree", resolved_tree, "-p", sim_commit, "-m", f"sim: {entry.branch}"],
                        env=env,
                    ).stdout.strip()
                    simulated_commits.append((entry, sim_commit))
                else:
                    sim_errors.append(
                        f"{entry.branch} conflicts when squashed onto {base_ref}: "
                        f"{', '.join(conflicts) if conflicts else mt.stdout.strip()}"
                    )
                    break

            expected_prev = b_oid

    if ancestry_errors:
        report.fail("Stack linear ancestry", "; ".join(ancestry_errors))
    else:
        report.ok("Stack linear ancestry", f"master -> {' -> '.join(e.branch for e in registry)}")

    for w in sim_warnings:
        report.warn("Dry-run squash simulation", w)
    if sim_errors:
        report.fail("Dry-run squash simulation", "; ".join(sim_errors))
    else:
        report.ok("Dry-run squash simulation", f"{len(simulated_commits)}/{len(registry)} branches squash cleanly onto {base_ref}")

    if skip_main_parity or main_oid is None:
        return

    # 1:1 main squash parity check
    if not is_ancestor(root, base_oid, main_oid):
        report.fail("Main squash parity", f"{main_ref} is not based on {base_ref}")
        return

    merges = rev_list(root, "--merges", f"{base_oid}..{main_oid}")
    if merges:
        report.fail("Main squash parity", f"{main_ref} contains merge commits above {base_ref}: {merges}")
        return

    main_commits = rev_list(root, "--reverse", f"{base_oid}..{main_oid}")
    if len(main_commits) != len(registry):
        extra = find_unabsorbed_main_commits(root, base_oid, main_oid, top_oid, len(registry))
        extra_msg = f"; unabsorbed commits on main: {', '.join(extra)}" if extra else ""
        report.fail(
            "Main squash parity",
            f"expected {len(registry)} squashed commits on {base_ref}..{main_ref}, found {len(main_commits)}{extra_msg}",
        )
        return

    tree_mismatches: list[str] = []
    for entry, mc in zip(registry, main_commits):
        b_oid = branch_oids[entry.branch]
        if tree_oid(root, mc) != tree_oid(root, b_oid):
            diff_files = run_git(root, ["diff", "--name-only", mc, b_oid]).stdout.splitlines()
            tree_mismatches.append(f"{entry.index}.{entry.branch} ({mc[:8]}) != {b_oid[:8]} [{', '.join(diff_files[:5])}]")

    if tree_mismatches:
        report.fail("Main squash parity", "; ".join(tree_mismatches))
    else:
        report.ok("Main squash parity", f"{len(main_commits)}/{len(registry)} commits match branch trees 1:1")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--remote", help="Validate refs/remotes/<remote>/* instead of refs/heads/*")
    parser.add_argument("--base", help="Base ref to test squashing onto (default: master or <remote>/master)")
    parser.add_argument("--main", help="Main ref to verify parity against (default: main or <remote>/main)")
    parser.add_argument("--skip-main-parity", action="store_true", help="Skip comparing existing main commits")
    parser.add_argument("--patches-only", action="store_true", help="Only validate conflict markers and patch series")
    parser.add_argument("--allow-upstream-edits", action="store_true", help="Do not fail on upstream-owned path edits")
    parser.add_argument("--chromium-src", type=Path, help="Optional unmodified Chromium source tree for full dry-run")
    parser.add_argument(
        "--warm-patch-cache",
        action="store_true",
        help="Populate build/patch_check_cache/<version>/ from tarball or googlesource if missing",
    )
    parser.add_argument(
        "--require-chromium-cache",
        action="store_true",
        help="Fail if pristine Chromium files are not available locally",
    )
    args = parser.parse_args()

    root = repo_root()
    report = CheckReport()

    if args.patches_only:
        _check_conflict_markers(root, report, refs=None)
        _check_patches(
            root,
            report,
            chromium_src=args.chromium_src,
            warm_patch_cache=args.warm_patch_cache,
            require_chromium_cache=args.require_chromium_cache,
        )
    else:
        _check_patches(
            root,
            report,
            chromium_src=args.chromium_src,
            warm_patch_cache=args.warm_patch_cache,
            require_chromium_cache=args.require_chromium_cache,
        )
        _check_branches(
            root,
            report,
            remote=args.remote,
            base_arg=args.base,
            main_arg=args.main,
            skip_main_parity=args.skip_main_parity,
            allow_upstream_edits=args.allow_upstream_edits,
        )

    if report.failures:
        print(f"\nSquash stack check FAILED ({len(report.failures)} issue(s)).", file=sys.stderr)
        return 1
    print("\nSquash stack check PASSED.")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
