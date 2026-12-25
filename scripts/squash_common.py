#!/usr/bin/env -S uv run python
"""Shared registry parsing, git plumbing, ownership, and restack helpers."""

from __future__ import annotations

import os
import re
import subprocess
from dataclasses import dataclass
from pathlib import Path

ARGENTUM_OVERRIDE_FILES = frozenset({"README.md", "SUPPORT.md", ".gitignore", "CODEOWNERS"})
ARGENTUM_OVERRIDE_PREFIXES = (".github/",)
INTENTIONALLY_REMOVED_FILES = frozenset({"shell.nix", ".requirements.txt"})

UPSTREAM_OWNED_EXACT = frozenset(
    {
        "LICENSE",
        "pruning.list",
        "domain_substitution.list",
        "domain_regex.list",
        "downloads.ini",
        "chromium_version.txt",
        "revision.txt",
    }
)
UPSTREAM_OWNED_PREFIXES = (
    "utils/",
    "devutils/",
    "patches/core/",
    "patches/extra/",
    "patches/upstream-fixes/",
)

_REGISTRY_ENTRY_RE = re.compile(r"^\s*(\d+)\.\s+\*\*([^*]+?)\s*\(`([^`]+)`\)\*\*:\s*(.+)$")


@dataclass(frozen=True)
class SquashBranchEntry:
    """Single registered squashable feature branch in squash order."""

    index: int
    title: str
    branch: str
    description: str


class SquashError(RuntimeError):
    """Raised when squash verification, restacking, or rebasing fails."""


def repo_root(start: Path | None = None) -> Path:
    """Return the git repository root containing `start`, cwd, or this script."""
    candidates = [start] if start is not None else [Path.cwd(), Path(__file__).resolve().parent]
    for cwd in candidates:
        res = subprocess.run(
            ["git", "rev-parse", "--show-toplevel"],
            cwd=cwd,
            capture_output=True,
            text=True,
            check=False,
        )
        if res.returncode == 0:
            return Path(res.stdout.strip())
    raise SquashError("Not inside a git repository")


def is_argentum_override(path: str) -> bool:
    """Return True if `path` is an intentional Argentum override of an upstream file."""
    return path in ARGENTUM_OVERRIDE_FILES or any(path.startswith(p) for p in ARGENTUM_OVERRIDE_PREFIXES)


def is_intentionally_removed(path: str) -> bool:
    """Return True if `path` is an upstream file intentionally deleted by Argentum."""
    return path in INTENTIONALLY_REMOVED_FILES or path.startswith(".github/")


def is_upstream_owned(path: str) -> bool:
    """Return True if `path` is owned by upstream ungoogled-chromium."""
    if path in UPSTREAM_OWNED_EXACT:
        return True
    if any(path.startswith(p) for p in UPSTREAM_OWNED_PREFIXES):
        return True
    p = Path(path)
    return p.parent == Path("docs") and path.endswith(".md")


def run_git(
    root: Path,
    args: list[str],
    *,
    env: dict[str, str] | None = None,
    check: bool = True,
) -> subprocess.CompletedProcess[str]:
    """Run a git command in `root` and return the CompletedProcess."""
    res = subprocess.run(
        ["git", *args],
        cwd=root,
        env=env,
        capture_output=True,
        text=True,
        check=False,
    )
    if check and res.returncode != 0:
        msg = res.stderr.strip() or res.stdout.strip() or f"exit code {res.returncode}"
        raise SquashError(f"git {' '.join(args)} failed: {msg}")
    return res


def rev_parse(root: Path, ref: str, *, env: dict[str, str] | None = None) -> str:
    """Resolve `ref` to a commit OID."""
    return run_git(root, ["rev-parse", "--verify", f"{ref}^{{commit}}"], env=env).stdout.strip()


def try_rev_parse(root: Path, ref: str, *, env: dict[str, str] | None = None) -> str | None:
    """Resolve `ref` to a commit OID, or return None if it does not exist."""
    res = run_git(root, ["rev-parse", "--verify", "--quiet", f"{ref}^{{commit}}"], env=env, check=False)
    return res.stdout.strip() if res.returncode == 0 else None


def tree_oid(root: Path, ref: str, *, env: dict[str, str] | None = None) -> str:
    """Return the tree OID for `ref`."""
    return run_git(root, ["rev-parse", "--verify", f"{ref}^{{tree}}"], env=env).stdout.strip()


def is_ancestor(root: Path, anc: str, desc: str, *, env: dict[str, str] | None = None) -> bool:
    """Return True if `anc` is an ancestor of `desc`."""
    res = run_git(root, ["merge-base", "--is-ancestor", anc, desc], env=env, check=False)
    return res.returncode == 0


def merge_base(root: Path, a: str, b: str, *, env: dict[str, str] | None = None) -> str:
    """Return the merge-base commit OID of `a` and `b`."""
    return run_git(root, ["merge-base", a, b], env=env).stdout.strip()


def rev_list(root: Path, *args: str, env: dict[str, str] | None = None) -> list[str]:
    """Return commit OIDs from `git rev-list`."""
    out = run_git(root, ["rev-list", *args], env=env).stdout
    return [line.strip() for line in out.splitlines() if line.strip()]


def resolve_branch_ref(root: Path, name: str, remote: str | None = None) -> str | None:
    """Resolve a branch name under `refs/heads/<name>` or `refs/remotes/<remote>/<name>`."""
    if remote:
        return try_rev_parse(root, f"refs/remotes/{remote}/{name}")
    return try_rev_parse(root, f"refs/heads/{name}")


def ephemeral_git_env(root: Path, temp_obj_dir: Path) -> dict[str, str]:
    """Build git env writing new objects to `temp_obj_dir` while reading from `.git/objects`."""
    obj_dir = run_git(root, ["rev-parse", "--path-format=absolute", "--git-path", "objects"]).stdout.strip()
    env = os.environ.copy()
    env["GIT_OBJECT_DIRECTORY"] = str(temp_obj_dir)
    env["GIT_ALTERNATE_OBJECT_DIRECTORIES"] = obj_dir
    # These commits are thrown away, and CI machines have no Git identity.
    for role in ("AUTHOR", "COMMITTER"):
        env[f"GIT_{role}_NAME"] = "argentum"
        env[f"GIT_{role}_EMAIL"] = "argentum@localhost"
    return env


def parse_squash_registry(markdown_text: str) -> list[SquashBranchEntry]:
    """Parse `## Squashable Branches (Squash Order)` from `docs/argentum/rebasing.md`."""
    lines = markdown_text.splitlines()
    in_section = False
    entries: list[SquashBranchEntry] = []
    seen_branches: set[str] = set()

    for line in lines:
        stripped = line.strip()
        if stripped == "## Squashable Branches (Squash Order)":
            in_section = True
            continue
        if in_section and stripped.startswith("## "):
            break
        if not in_section:
            continue
        m = _REGISTRY_ENTRY_RE.match(line)
        if not m:
            continue
        idx = int(m.group(1))
        title = m.group(2).strip()
        branch = m.group(3).strip()
        desc = m.group(4).strip()
        if branch in seen_branches:
            raise SquashError(f"Duplicate branch {branch!r} in Squashable Branches registry")
        seen_branches.add(branch)
        entries.append(SquashBranchEntry(index=idx, title=title, branch=branch, description=desc))

    if not entries:
        raise SquashError("No entries found under '## Squashable Branches (Squash Order)'")

    expected_indices = list(range(1, len(entries) + 1))
    actual_indices = [e.index for e in entries]
    if actual_indices != expected_indices:
        raise SquashError(f"Non-contiguous squash order indices: {actual_indices} (expected {expected_indices})")
    return entries


def _is_branch_prefix(shorter: list[SquashBranchEntry], longer: list[SquashBranchEntry]) -> bool:
    return [e.branch for e in shorter] == [e.branch for e in longer[: len(shorter)]]


def _read_registry_at_ref(root: Path, ref: str) -> list[SquashBranchEntry] | None:
    res = run_git(root, ["show", f"{ref}:docs/argentum/rebasing.md"], check=False)
    if res.returncode != 0:
        return None
    try:
        return parse_squash_registry(res.stdout)
    except SquashError:
        return None


def load_squash_registry(
    root: Path,
    *,
    remote: str | None = None,
    registry_ref: str | None = None,
) -> list[SquashBranchEntry]:
    """Load the complete squash registry, resolving across stacked branch tips if needed."""
    rel_path = "docs/argentum/rebasing.md"
    if registry_ref is not None:
        entries = _read_registry_at_ref(root, registry_ref)
        if entries is None:
            raise SquashError(f"Could not parse {rel_path} at ref {registry_ref!r}")
        return entries

    candidates: list[list[SquashBranchEntry]] = []
    if not remote:
        wt_file = root / rel_path
        if wt_file.is_file():
            try:
                candidates.append(parse_squash_registry(wt_file.read_text(encoding="utf-8")))
            except SquashError:
                pass

    main_ref = f"refs/remotes/{remote}/main" if remote else "refs/heads/main"
    if try_rev_parse(root, main_ref):
        parsed = _read_registry_at_ref(root, main_ref)
        if parsed:
            candidates.append(parsed)

    if not candidates:
        ref_prefix = f"refs/remotes/{remote}/" if remote else "refs/heads/"
        refs = [
            line.strip()
            for line in run_git(root, ["for-each-ref", "--format=%(refname)", ref_prefix]).stdout.splitlines()
            if line.strip()
        ]
        for ref in refs:
            parsed = _read_registry_at_ref(root, ref)
            if parsed:
                candidates.append(parsed)

    if not candidates:
        raise SquashError(f"Could not locate a valid {rel_path} in working tree or {main_ref}")

    best = max(candidates, key=len)
    for cand in candidates:
        if not _is_branch_prefix(cand, best):
            raise SquashError(
                f"Inconsistent squash registries between {rel_path} sources: "
                f"{[e.branch for e in cand]} vs {[e.branch for e in best]}"
            )

    # Follow the tail branch tip to fixed point in case a newly registered branch
    # is not yet squashed onto `main` or checked out in the working tree.
    seen_tails: set[str] = set()
    while best:
        tail = best[-1].branch
        if tail in seen_tails:
            break
        seen_tails.add(tail)
        tail_ref = f"refs/remotes/{remote}/{tail}" if remote else f"refs/heads/{tail}"
        if not try_rev_parse(root, tail_ref):
            break
        tail_entries = _read_registry_at_ref(root, tail_ref)
        if tail_entries and len(tail_entries) > len(best) and _is_branch_prefix(best, tail_entries):
            best = tail_entries
        else:
            break

    return best


def _commit_patch_id(root: Path, commit: str) -> str:
    diff_proc = subprocess.run(
        ["git", "diff-tree", "-p", "--no-renames", commit],
        cwd=root,
        capture_output=True,
        check=True,
    )
    pid_proc = subprocess.run(
        ["git", "patch-id", "--stable"],
        cwd=root,
        input=diff_proc.stdout,
        capture_output=True,
        check=True,
    )
    out = pid_proc.stdout.decode("utf-8", errors="replace").strip()
    return out.split()[0] if out else ""


def find_unabsorbed_main_commits(
    root: Path,
    base_oid: str,
    main_oid: str,
    top_branch_oid: str,
    expected_count: int,
) -> list[str]:
    """Return `main` commits beyond `expected_count` whose changes are not in `top_branch_oid`."""
    mb = merge_base(root, base_oid, main_oid)
    main_commits = rev_list(root, "--reverse", f"{mb}..{main_oid}")
    if len(main_commits) <= expected_count:
        return []
    if tree_oid(root, main_oid) == tree_oid(root, top_branch_oid):
        return []

    branch_mb = merge_base(root, mb, top_branch_oid)
    branch_commits = rev_list(root, f"{branch_mb}..{top_branch_oid}")
    known_patch_ids = {_commit_patch_id(root, c) for c in branch_commits}
    known_patch_ids.discard("")

    unabsorbed: list[str] = []
    for extra in main_commits[expected_count:]:
        pid = _commit_patch_id(root, extra)
        if not pid or pid not in known_patch_ids:
            subj = run_git(root, ["show", "-s", "--format=%h %s", extra]).stdout.strip()
            unabsorbed.append(subj)
    return unabsorbed


def ensure_clean_worktree(root: Path) -> None:
    """Raise SquashError if working tree is dirty or an operation is in progress."""
    git_dir = Path(run_git(root, ["rev-parse", "--path-format=absolute", "--git-dir"]).stdout.strip())
    for marker in ("rebase-merge", "rebase-apply", "MERGE_HEAD", "CHERRY_PICK_HEAD"):
        if (git_dir / marker).exists():
            raise SquashError(f"Git operation already in progress ({marker} exists)")
    status = run_git(root, ["status", "--porcelain"]).stdout.strip()
    if status:
        raise SquashError("Working tree has uncommitted changes; commit or stash them first.")


def current_checkout(root: Path) -> tuple[str | None, str]:
    """Return `(symbolic_branch_name_or_None, head_oid)`."""
    head_oid = rev_parse(root, "HEAD")
    res = run_git(root, ["symbolic-ref", "--quiet", "--short", "HEAD"], check=False)
    branch = res.stdout.strip() if res.returncode == 0 else None
    return branch, head_oid


def restore_checkout(root: Path, branch: str | None, head_oid: str) -> None:
    """Restore previous checked-out branch or detached HEAD."""
    if branch:
        run_git(root, ["checkout", "-q", branch])
    else:
        run_git(root, ["checkout", "-q", "--detach", head_oid])


def rollback_refs(root: Path, orig_oids: dict[str, str], orig_branch: str | None, orig_head: str) -> None:
    """Abort any active rebase and restore branch refs and checkout."""
    git_dir = Path(run_git(root, ["rev-parse", "--path-format=absolute", "--git-dir"]).stdout.strip())
    if (git_dir / "rebase-merge").exists() or (git_dir / "rebase-apply").exists():
        run_git(root, ["rebase", "--abort"], check=False)
    for ref_name, oid in orig_oids.items():
        run_git(root, ["update-ref", f"refs/heads/{ref_name}", oid])
    restore_checkout(root, orig_branch, orig_head)


def restack_branches(
    root: Path,
    registry: list[SquashBranchEntry],
    *,
    base_ref: str = "master",
    old_base_oid: str | None = None,
    auto_resolve_overrides: bool = True,
    rollback_on_error: bool = True,
) -> list[tuple[str, str, str]]:
    """Cascade-rebase registered branches onto `base_ref` in squash order.

    Returns a list of `(branch, old_oid, new_oid)` tuples.
    """
    ensure_clean_worktree(root)
    orig_branch, orig_head = current_checkout(root)
    orig_oids: dict[str, str] = {}
    for entry in registry:
        oid = resolve_branch_ref(root, entry.branch)
        if oid is None:
            raise SquashError(f"Missing local branch refs/heads/{entry.branch}")
        orig_oids[entry.branch] = oid

    git_dir = Path(run_git(root, ["rev-parse", "--path-format=absolute", "--git-dir"]).stdout.strip())
    new_base_oid = rev_parse(root, base_ref)
    prev_old_tip = old_base_oid or new_base_oid
    new_prev_tip = new_base_oid
    prev_branch_name: str | None = base_ref
    results: list[tuple[str, str, str]] = []

    try:
        for entry in registry:
            old_tip = orig_oids[entry.branch]
            if is_ancestor(root, new_prev_tip, old_tip) and prev_old_tip == new_prev_tip:
                prev_old_tip = old_tip
                new_prev_tip = old_tip
                prev_branch_name = entry.branch
                results.append((entry.branch, old_tip, old_tip))
                continue

            if is_ancestor(root, prev_old_tip, old_tip):
                cut = prev_old_tip
            else:
                fp_res = run_git(
                    root,
                    ["merge-base", "--fork-point", prev_branch_name, entry.branch],
                    check=False,
                )
                fp = fp_res.stdout.strip()
                if fp_res.returncode == 0 and fp and is_ancestor(root, fp, old_tip):
                    cut = fp
                else:
                    cut = merge_base(root, new_prev_tip, old_tip)

            rebase_res = run_git(
                root,
                ["rebase", "--onto", new_prev_tip, cut, entry.branch],
                check=False,
            )
            if rebase_res.returncode != 0:
                if not auto_resolve_overrides:
                    raise SquashError(
                        f"Rebase conflict on {entry.branch}:\n{rebase_res.stdout}\n{rebase_res.stderr}"
                    )
                while (git_dir / "rebase-merge").exists() or (git_dir / "rebase-apply").exists():
                    unmerged = [
                        line.strip()
                        for line in run_git(root, ["diff", "--name-only", "--diff-filter=U"]).stdout.splitlines()
                        if line.strip()
                    ]
                    if not unmerged:
                        raise SquashError(f"Rebase stopped on {entry.branch} with no unmerged paths")

                    for path in unmerged:
                        has_theirs = run_git(root, ["cat-file", "-e", f":3:{path}"], check=False).returncode == 0
                        if not has_theirs and (is_intentionally_removed(path) or is_argentum_override(path)):
                            run_git(root, ["rm", "-f", "--", path])
                        elif has_theirs and is_argentum_override(path):
                            run_git(root, ["checkout", "--theirs", "--", path])
                            run_git(root, ["add", "--", path])
                        else:
                            raise SquashError(
                                f"Unexpected rebase conflict on {entry.branch} at path(s): {', '.join(unmerged)}"
                            )

                    cont_env = os.environ.copy()
                    cont_env["GIT_EDITOR"] = "true"
                    cont_res = run_git(root, ["rebase", "--continue"], env=cont_env, check=False)
                    if cont_res.returncode != 0 and not (
                        (git_dir / "rebase-merge").exists() or (git_dir / "rebase-apply").exists()
                    ):
                        raise SquashError(
                            f"git rebase --continue failed on {entry.branch}:\n{cont_res.stdout}\n{cont_res.stderr}"
                        )

            new_tip = rev_parse(root, f"refs/heads/{entry.branch}")
            results.append((entry.branch, old_tip, new_tip))
            prev_old_tip = old_tip
            new_prev_tip = new_tip
            prev_branch_name = entry.branch

        restore_checkout(root, orig_branch, orig_head)
        return results
    except Exception:
        if rollback_on_error:
            rollback_refs(root, orig_oids, orig_branch, orig_head)
        raise
