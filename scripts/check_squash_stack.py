#!/usr/bin/env -S uv run python
"""Programmatically verify Argentum squash-stack integrity, patch series, and merge conflicts."""

from __future__ import annotations

import argparse
import os
import re
import subprocess
import sys
import tempfile
from pathlib import Path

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
_DIFF_SECTION_HDR_RE = re.compile(r"^--- ([^\t\n ]+)[^\n]*\n\+\+\+ ([^\t\n ]+)[^\n]*\n", re.M)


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


def _norm_patch_path(raw: str) -> str | None:
    if raw == "/dev/null":
        return None
    parts = Path(raw).parts
    return str(Path(*parts[1:])) if len(parts) > 1 else raw


def _split_patch_sections(patch_text: str) -> list[tuple[str | None, str | None, str]]:
    matches = list(_DIFF_SECTION_HDR_RE.finditer(patch_text))
    sections: list[tuple[str | None, str | None, str]] = []
    for i, m in enumerate(matches):
        end = matches[i + 1].start() if i + 1 < len(matches) else len(patch_text)
        chunk = patch_text[m.start() : end]
        sections.append((_norm_patch_path(m.group(1)), _norm_patch_path(m.group(2)), chunk))
    return sections


def _parse_series(series_file: Path) -> list[str]:
    entries: list[str] = []
    for raw in series_file.read_text(encoding="utf-8").splitlines():
        line = raw.split("#", 1)[0].strip()
        if line:
            entries.append(line)
    return entries


def _check_patches(root: Path, report: CheckReport, chromium_src: Path | None = None) -> None:
    third_party = root / "devutils" / "third_party"
    if str(third_party) not in sys.path:
        sys.path.insert(0, str(third_party))
    import unidiff  # pylint: disable=import-error,import-outside-toplevel

    arg_patches = root / "argentum" / "patches"
    series_files = [arg_patches / "series"] + [arg_patches / os_name / "series" for os_name in ("linux", "macos", "windows")]

    all_referenced: set[str] = set()
    series_errors: list[str] = []
    os_entries: dict[str, list[Path]] = {}

    for sfile in series_files:
        if not sfile.is_file():
            series_errors.append(f"missing series file: {sfile.relative_to(root)}")
            continue
        entries = _parse_series(sfile)
        if len(entries) != len(set(entries)):
            series_errors.append(f"duplicate entries in {sfile.relative_to(root)}")
        resolved_list: list[Path] = []
        for rel in entries:
            target = sfile.parent / rel
            if not target.is_file():
                series_errors.append(f"missing patch {rel} listed in {sfile.relative_to(root)}")
                continue
            rel_from_arg = target.relative_to(arg_patches).as_posix()
            if rel_from_arg in all_referenced:
                series_errors.append(f"patch referenced twice: {rel_from_arg}")
            all_referenced.add(rel_from_arg)
            resolved_list.append(target)
        key = "common" if sfile.parent == arg_patches else sfile.parent.name
        os_entries[key] = resolved_list

    on_disk = {p.relative_to(arg_patches).as_posix() for p in arg_patches.rglob("*.patch")}
    unused = sorted(on_disk - all_referenced)
    if unused:
        series_errors.append(f"unused patches under argentum/patches/: {unused}")

    if series_errors:
        report.fail("Argentum patch series", "; ".join(series_errors))
        return
    report.ok("Argentum patch series", f"{len(all_referenced)} patches across 4 series files")

    # Parse every patch with unidiff (upstream + Argentum)
    parse_errors: list[str] = []
    patch_dirs = [root / "patches", arg_patches] + [arg_patches / os_name for os_name in ("linux", "macos", "windows")]
    checked_count = 0
    for pdir in patch_dirs:
        sfile = pdir / "series"
        if not sfile.is_file():
            continue
        for rel in _parse_series(sfile):
            pfile = pdir / rel
            checked_count += 1
            text = pfile.read_text(encoding="utf-8")
            if not text.endswith("\n"):
                parse_errors.append(f"{pfile.relative_to(root)}: missing trailing newline")
            try:
                ps = unidiff.PatchSet.from_filename(str(pfile), encoding="utf-8")
                for pf in ps:
                    for h in pf:
                        if not h.is_valid():
                            parse_errors.append(f"{pfile.relative_to(root)} ({pf.path}): invalid hunk {h!r}")
            except Exception as exc:  # pylint: disable=broad-except
                parse_errors.append(f"{pfile.relative_to(root)}: {exc}")

    if parse_errors:
        report.fail("Unified diff hunk validation", "; ".join(parse_errors[:5]))
    else:
        report.ok("Unified diff hunk validation", f"{checked_count} patches parsed cleanly")

    # Offline inter-patch stacking on newly created files across each OS chain
    upstream_patches = [root / "patches" / rel for rel in _parse_series(root / "patches" / "series")]
    stack_errors: list[str] = []
    for os_name in ("linux", "macos", "windows"):
        chain = upstream_patches + os_entries.get("common", []) + os_entries.get(os_name, [])
        with tempfile.TemporaryDirectory() as tmp:
            tdir = Path(tmp)
            created_files: set[str] = set()
            for pfile in chain:
                sections = _split_patch_sections(pfile.read_text(encoding="utf-8"))
                for src_f, dst_f, chunk in sections:
                    if src_f is None and dst_f is not None:
                        created_files.add(dst_f)
                    target = dst_f or src_f
                    if target is None or target not in created_files:
                        continue
                    res = subprocess.run(
                        [
                            "patch",
                            "-p1",
                            "--ignore-whitespace",
                            "-d",
                            str(tdir),
                            "--no-backup-if-mismatch",
                            "--forward",
                        ],
                        input=chunk,
                        capture_output=True,
                        text=True,
                        check=False,
                    )
                    if res.returncode != 0:
                        detail = (res.stdout + "\n" + res.stderr).strip().splitlines()
                        msg = " | ".join(detail[-4:]) if detail else f"exit {res.returncode}"
                        stack_errors.append(f"[{os_name}] {pfile.relative_to(root)} -> {target}: {msg}")

    if stack_errors:
        report.fail("Offline inter-patch stacking", "; ".join(stack_errors[:5]))
    else:
        report.ok("Offline inter-patch stacking", "all newly added files patch cleanly in series order")

    if chromium_src is not None:
        if not chromium_src.is_dir():
            report.fail("Chromium source dry-run", f"not a directory: {chromium_src}")
            return
        res = subprocess.run(
            ["uv", "run", str(root / "devutils" / "validate_patches.py"), "-l", str(chromium_src)],
            cwd=root,
            capture_output=True,
            text=True,
            check=False,
        )
        if res.returncode != 0:
            report.fail("Chromium source dry-run", (res.stderr or res.stdout).strip())
        else:
            report.ok("Chromium source dry-run", f"validated against {chromium_src}")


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
    args = parser.parse_args()

    root = repo_root()
    report = CheckReport()

    if args.patches_only:
        _check_conflict_markers(root, report, refs=None)
        _check_patches(root, report, chromium_src=args.chromium_src)
    else:
        _check_patches(root, report, chromium_src=args.chromium_src)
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
