#!/usr/bin/env -S uv run python
"""Hermetic pytest suite for squash_common, check_squash_stack, rebuild_main_squash, and rebase_upstream."""

from __future__ import annotations

import os
import subprocess
import sys
from pathlib import Path

import pytest

SCRIPTS_DIR = Path(__file__).resolve().parent
if str(SCRIPTS_DIR) not in sys.path:
    sys.path.insert(0, str(SCRIPTS_DIR))

from rebuild_main_squash import rebuild_main_squash  # noqa: E402
from squash_common import (  # noqa: E402
    SquashError,
    load_squash_registry,
    parse_squash_registry,
)

REAL_ROOT = SCRIPTS_DIR.parent


def _git(repo: Path, *args: str) -> str:
    env = os.environ.copy()
    env.setdefault("GIT_AUTHOR_NAME", "Test User")
    env.setdefault("GIT_AUTHOR_EMAIL", "test@example.com")
    env.setdefault("GIT_COMMITTER_NAME", "Test User")
    env.setdefault("GIT_COMMITTER_EMAIL", "test@example.com")
    res = subprocess.run(["git", *args], cwd=repo, env=env, capture_output=True, text=True, check=True)
    return res.stdout.strip()


def _commit_file(repo: Path, rel: str, content: str, msg: str, *, no_verify: bool = False) -> str:
    fp = repo / rel
    fp.parent.mkdir(parents=True, exist_ok=True)
    fp.write_text(content, encoding="utf-8")
    _git(repo, "add", rel)
    args = ["commit", "--no-verify", "-m", msg] if no_verify else ["commit", "-m", msg]
    _git(repo, *args)
    return _git(repo, "rev-parse", "HEAD")


def _init_stacked_repo(tmp_path: Path) -> Path:
    repo = tmp_path / "repo"
    repo.mkdir()
    _git(repo, "init", "-b", "master")
    _git(repo, "config", "user.name", "Test User")
    _git(repo, "config", "user.email", "test@example.com")

    # Minimal upstream files + devutils/third_party & scripts/.githooks symlinks so scripts/hooks work inside tmp repo
    (repo / "scripts").symlink_to(SCRIPTS_DIR)
    (repo / ".githooks").symlink_to(REAL_ROOT / ".githooks")
    (repo / ".gitignore").write_text("/build\n", encoding="utf-8")
    (repo / "devutils").mkdir()
    (repo / "devutils" / "third_party").symlink_to(REAL_ROOT / "devutils" / "third_party")
    (repo / "devutils" / "validate_config.py").write_text("#!/usr/bin/env python3\nprint('ok')\n", encoding="utf-8")
    (repo / "patches").mkdir()
    (repo / "patches" / "series").write_text("", encoding="utf-8")
    (repo / "docs").mkdir()
    (repo / "docs" / "flags.md").write_text("# Upstream Flags\n", encoding="utf-8")
    (repo / "README.md").write_text("# Upstream README\n", encoding="utf-8")
    (repo / "shell.nix").write_text("# upstream shell.nix\n", encoding="utf-8")
    (repo / "chromium_version.txt").write_text("159.0.0.1\n", encoding="utf-8")
    (repo / "revision.txt").write_text("1\n", encoding="utf-8")
    _git(repo, "add", "-A")
    _git(repo, "commit", "-m", "upstream: initial")

    # Branch 1: docs/rebrand-argentum (lists only branch 1 in its rebasing.md)
    _git(repo, "checkout", "-b", "docs/rebrand-argentum")
    _commit_file(
        repo,
        "docs/argentum/rebasing.md",
        "# Rebasing\n\n## Squashable Branches (Squash Order)\n\n"
        "1. **Branding (`docs/rebrand-argentum`)**: Branding and docs.\n\n## Rules\n",
        "docs(rebasing): register branding",
    )
    _commit_file(repo, "README.md", "# Argentum README\n", "docs: rebrand readme")

    # Branch 2: feat/build-environment (lists branches 1 & 2, deletes shell.nix, adds argentum/patches)
    _git(repo, "checkout", "-b", "feat/build-environment")
    _git(repo, "rm", "shell.nix")
    (repo / "argentum" / "patches" / "linux").mkdir(parents=True)
    (repo / "argentum" / "patches" / "macos").mkdir(parents=True)
    (repo / "argentum" / "patches" / "windows").mkdir(parents=True)
    (repo / "argentum" / "patches" / "series").write_text(
        "0001-add.patch\n0002-edit.patch\n", encoding="utf-8"
    )
    for os_name in ("linux", "macos", "windows"):
        (repo / "argentum" / "patches" / os_name / "series").write_text("", encoding="utf-8")
    (repo / "argentum" / "patches" / "0001-add.patch").write_text(
        "--- /dev/null\n+++ b/foo.txt\n@@ -0,0 +1,2 @@\n+line1\n+line2\n",
        encoding="utf-8",
    )
    (repo / "argentum" / "patches" / "0002-edit.patch").write_text(
        "--- a/foo.txt\n+++ b/foo.txt\n@@ -1,2 +1,3 @@\n line1\n line2\n+line3\n",
        encoding="utf-8",
    )
    (repo / "docs" / "argentum" / "rebasing.md").write_text(
        "# Rebasing\n\n## Squashable Branches (Squash Order)\n\n"
        "1. **Branding (`docs/rebrand-argentum`)**: Branding and docs.\n"
        "2. **Build (`feat/build-environment`)**: Build setup.\n\n## Rules\n",
        encoding="utf-8",
    )
    _git(repo, "add", "-A")
    _git(repo, "commit", "-m", "build: setup patches and remove shell.nix")

    _git(repo, "checkout", "-b", "main", "master")
    rebuild_main_squash(repo)
    _git(repo, "checkout", "main")
    return repo


def _run_script(repo: Path, script_name: str, *args: str) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        ["uv", "run", str(SCRIPTS_DIR / script_name), *args],
        cwd=repo,
        capture_output=True,
        text=True,
        check=False,
    )


def test_parse_and_load_registry_fixed_point(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    # Even if main is reset to master, load_squash_registry walks from working tree / branch tips
    reg = load_squash_registry(repo)
    assert [e.branch for e in reg] == ["docs/rebrand-argentum", "feat/build-environment"]

    with pytest.raises(SquashError):
        parse_squash_registry("# empty\n")


def test_clean_stack_passes_check(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    res = _run_script(repo, "check_squash_stack.py")
    assert res.returncode == 0, res.stdout + res.stderr
    assert "Squash stack check PASSED" in res.stdout


def test_unabsorbed_main_commit_detected_and_rescued(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    stray = _commit_file(repo, "docs/argentum/pending.md", "# Pending\n", "docs: pending")

    res = _run_script(repo, "check_squash_stack.py")
    assert res.returncode == 1
    assert "unabsorbed commits on main" in res.stdout

    with pytest.raises(SquashError, match="unabsorbed commit"):
        rebuild_main_squash(repo)

    # Cherry-pick onto top branch, then rebuild_main_squash succeeds
    _git(repo, "checkout", "feat/build-environment")
    _git(repo, "cherry-pick", stray)
    _git(repo, "checkout", "main")
    rebuild_main_squash(repo)
    res2 = _run_script(repo, "check_squash_stack.py")
    assert res2.returncode == 0, res2.stdout + res2.stderr


def test_conflict_markers_detected(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    _git(repo, "checkout", "feat/build-environment")
    _commit_file(repo, "bad.txt", "<<<<<<< HEAD\na\n=======\nb\n>>>>>>> other\n", "oops")
    res = _run_script(repo, "check_squash_stack.py")
    assert res.returncode == 1
    assert "[FAIL] Conflict markers" in res.stdout


def test_diverged_branch_conflict_detected(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    _git(repo, "checkout", "docs/rebrand-argentum")
    _commit_file(repo, "shared.txt", "from-branding\n", "edit shared on branding")
    _git(repo, "checkout", "feat/build-environment")
    _commit_file(repo, "shared.txt", "from-build\n", "conflicting shared on build")

    res = _run_script(repo, "check_squash_stack.py")
    assert res.returncode == 1
    assert "[FAIL] Stack linear ancestry" in res.stdout
    assert "[FAIL] Dry-run squash simulation" in res.stdout


def test_inter_patch_stacking_failure_detected(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    _git(repo, "checkout", "feat/build-environment")
    _commit_file(
        repo,
        "argentum/patches/0002-edit.patch",
        "--- a/foo.txt\n+++ b/foo.txt\n@@ -1,2 +1,2 @@\n line1\n-WRONG_REMOVE\n+line3\n",
        "break 0002 context",
    )
    res = _run_script(repo, "check_squash_stack.py", "--patches-only")
    assert res.returncode == 1
    assert "[FAIL] Offline inter-patch stacking" in res.stdout


def test_rebase_upstream_auto_resolves_overrides_and_deletions(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    # Create a simulated upstream/master commit touching docs/flags.md, README.md, and shell.nix
    old_master = _git(repo, "rev-parse", "master")
    _git(repo, "checkout", "--detach", old_master)
    _commit_file(repo, "docs/flags.md", "# Upstream Flags v2\n", "upstream: update flags.md")
    _commit_file(repo, "README.md", "# Upstream README v2\n", "upstream: update README.md")
    new_upstream = _commit_file(repo, "shell.nix", "# upstream shell.nix v2\n", "upstream: update shell.nix")
    _git(repo, "update-ref", "refs/remotes/upstream/master", new_upstream)
    _git(repo, "checkout", "main")

    dry = _run_script(repo, "rebase_upstream.py", "--no-fetch", "--dry-run")
    assert dry.returncode == 0, dry.stdout + dry.stderr
    assert "[WARN] Dry-run squash simulation" in dry.stdout

    run = _run_script(repo, "rebase_upstream.py", "--no-fetch")
    assert run.returncode == 0, run.stdout + run.stderr
    assert _git(repo, "rev-parse", "master") == new_upstream
    assert (repo / "README.md").read_text(encoding="utf-8") == "# Argentum README\n"
    assert not (repo / "shell.nix").exists()
    assert "Upstream Flags v2" in (repo / "docs" / "flags.md").read_text(encoding="utf-8")


def _git_unchecked(repo: Path, *args: str) -> subprocess.CompletedProcess[str]:
    env = os.environ.copy()
    env.setdefault("GIT_AUTHOR_NAME", "Test User")
    env.setdefault("GIT_AUTHOR_EMAIL", "test@example.com")
    env.setdefault("GIT_COMMITTER_NAME", "Test User")
    env.setdefault("GIT_COMMITTER_EMAIL", "test@example.com")
    return subprocess.run(["git", *args], cwd=repo, env=env, capture_output=True, text=True, check=False)


def test_install_git_hooks_and_check(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    chk_before = _run_script(repo, "install_git_hooks.py", "--check")
    assert chk_before.returncode == 1

    inst = _run_script(repo, "install_git_hooks.py")
    assert inst.returncode == 0, inst.stdout + inst.stderr

    chk_after = _run_script(repo, "install_git_hooks.py", "--check")
    assert chk_after.returncode == 0, chk_after.stdout + chk_after.stderr


def test_hook_blocks_direct_commits_on_main_and_master(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    assert _run_script(repo, "install_git_hooks.py").returncode == 0

    for protected in ("main", "master"):
        _git(repo, "checkout", protected)
        (repo / "direct.txt").write_text("oops\n", encoding="utf-8")
        _git(repo, "add", "direct.txt")
        res = _git_unchecked(repo, "commit", "-m", f"direct on {protected}")
        assert res.returncode != 0
        assert f"Direct commits to '{protected}' are forbidden" in res.stderr
        _git(repo, "reset", "HEAD", "--", "direct.txt")
        (repo / "direct.txt").unlink()


def test_hook_blocks_merge_commits_on_main_and_feature_branches(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    assert _run_script(repo, "install_git_hooks.py").returncode == 0

    _git(repo, "checkout", "-b", "scratch", "master")
    _commit_file(repo, "scratch.txt", "scratch\n", "scratch commit")

    for target in ("main", "feat/build-environment"):
        _git(repo, "checkout", target)
        res = _git_unchecked(repo, "merge", "--no-ff", "scratch", "-m", "bad merge")
        assert res.returncode != 0
        assert "forbidden" in res.stderr.lower()
        _git(repo, "merge", "--abort")


def test_hook_blocks_downstream_stack_conflict_and_allows_clean_commit(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    assert _run_script(repo, "install_git_hooks.py").returncode == 0

    # feat/build-environment modifies argentum/patches/0001-add.patch; touching the same file
    # differently on docs/rebrand-argentum would conflict in feat/build-environment.
    _git(repo, "checkout", "docs/rebrand-argentum")
    (repo / "argentum" / "patches").mkdir(parents=True, exist_ok=True)
    (repo / "argentum" / "patches" / "0001-add.patch").write_text("conflicting content\n", encoding="utf-8")
    _git(repo, "add", "argentum/patches/0001-add.patch")
    bad = _git_unchecked(repo, "commit", "-m", "conflicting edit on branding")
    assert bad.returncode != 0
    assert "feat/build-environment" in bad.stderr
    assert "argentum/patches/0001-add.patch" in bad.stderr
    _git(repo, "reset", "HEAD", "--", "argentum/patches/0001-add.patch")
    (repo / "argentum" / "patches" / "0001-add.patch").unlink()

    # Non-conflicting commit on docs/rebrand-argentum succeeds
    (repo / "docs" / "argentum" / "notes.md").write_text("# Notes\n", encoding="utf-8")
    _git(repo, "add", "docs/argentum/notes.md")
    good = _git_unchecked(repo, "commit", "-m", "clean docs commit")
    assert good.returncode == 0, good.stdout + good.stderr


def test_hook_blocks_chromium_patch_conflict_and_bad_prefix(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    assert _run_script(repo, "install_git_hooks.py").returncode == 0

    # Populate pristine Chromium cache for a file touched by a new Argentum patch
    cache_dir = repo / "build" / "patch_check_cache" / "159.0.0.1" / "chrome"
    cache_dir.mkdir(parents=True, exist_ok=True)
    (cache_dir / "browser.cc").write_text("int main() {\n  return 0;\n}\n", encoding="utf-8")

    _git(repo, "checkout", "feat/build-environment")

    # 1. Malformed a/a/ prefix is blocked
    (repo / "argentum" / "patches" / "0002-edit.patch").write_text(
        "--- a/a/foo.txt\n+++ b/b/foo.txt\n@@ -1,2 +1,3 @@\n line1\n line2\n+line3\n",
        encoding="utf-8",
    )
    _git(repo, "add", "argentum/patches/0002-edit.patch")
    bad_hdr = _git_unchecked(repo, "commit", "-m", "bad patch header")
    assert bad_hdr.returncode != 0
    assert "invalid -p1 source header" in bad_hdr.stderr
    _git(repo, "checkout", "--", "argentum/patches/0002-edit.patch")

    # 2. Patch conflicting with cached pristine Chromium file is blocked
    (repo / "argentum" / "patches" / "0003-chromium.patch").write_text(
        "--- a/chrome/browser.cc\n+++ b/chrome/browser.cc\n@@ -1,3 +1,3 @@\n int main() {\n-  return 999;\n+  return 1;\n }\n",
        encoding="utf-8",
    )
    (repo / "argentum" / "patches" / "series").write_text(
        "0001-add.patch\n0002-edit.patch\n0003-chromium.patch\n",
        encoding="utf-8",
    )
    _git(repo, "add", "argentum/patches/0003-chromium.patch", "argentum/patches/series")
    bad_chr = _git_unchecked(repo, "commit", "-m", "conflicting chromium patch")
    assert bad_chr.returncode != 0
    assert "Chromium/Argentum patch conflict detected" in bad_chr.stderr


def test_pre_push_blocks_tampered_main_and_allows_squashed_main(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    bare = tmp_path / "remote.git"
    subprocess.run(["git", "init", "--bare", str(bare)], check=True, capture_output=True)
    _git(repo, "remote", "add", "origin", str(bare))
    assert _run_script(repo, "install_git_hooks.py").returncode == 0

    # Tamper with main using --no-verify
    _git(repo, "checkout", "main")
    (repo / "stray.txt").write_text("stray\n", encoding="utf-8")
    _git(repo, "add", "stray.txt")
    _git(repo, "commit", "--no-verify", "-m", "stray commit bypassing hook")

    push_bad = _git_unchecked(repo, "push", "origin", "main")
    assert push_bad.returncode != 0
    assert "Main squash parity" in push_bad.stdout or "Main squash parity" in push_bad.stderr

    # Restore clean squashed main
    rebuild_main_squash(repo, discard_unregistered_main=True)
    push_ok = _git_unchecked(repo, "push", "origin", "master", "main", "docs/rebrand-argentum", "feat/build-environment")
    assert push_ok.returncode == 0, push_ok.stdout + push_ok.stderr


def test_rebase_upstream_succeeds_with_hooks_enabled(tmp_path: Path) -> None:
    repo = _init_stacked_repo(tmp_path)
    assert _run_script(repo, "install_git_hooks.py").returncode == 0

    old_master = _git(repo, "rev-parse", "master")
    _git(repo, "checkout", "--detach", old_master)
    _commit_file(repo, "docs/flags.md", "# Upstream Flags v3\n", "upstream: flags v3", no_verify=True)
    _commit_file(repo, "README.md", "# Upstream README v3\n", "upstream: readme v3", no_verify=True)
    new_upstream = _commit_file(repo, "shell.nix", "# upstream shell.nix v3\n", "upstream: shell v3", no_verify=True)
    _git(repo, "update-ref", "refs/remotes/upstream/master", new_upstream)
    _git(repo, "checkout", "main")

    run = _run_script(repo, "rebase_upstream.py", "--no-fetch")
    assert run.returncode == 0, run.stdout + run.stderr
    assert _git(repo, "rev-parse", "master") == new_upstream


def test_simulation_needs_no_git_identity(tmp_path: Path, monkeypatch: pytest.MonkeyPatch):
    repo = _init_stacked_repo(tmp_path)
    _git(repo, "config", "--remove-section", "user")
    _git(repo, "config", "user.useConfigOnly", "true")
    monkeypatch.setenv("GIT_CONFIG_GLOBAL", os.devnull)
    monkeypatch.setenv("GIT_CONFIG_SYSTEM", os.devnull)
    assert rebuild_main_squash(repo, dry_run=True)
