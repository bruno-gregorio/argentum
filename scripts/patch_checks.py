#!/usr/bin/env -S uv run python
"""Reusable Chromium and Argentum GNU Quilt patch validation and pristine cache helpers."""

from __future__ import annotations

import base64
import re
import shutil
import subprocess
import sys
import tempfile
import time
import urllib.error
import urllib.request
from pathlib import Path

_DIFF_SECTION_HDR_RE = re.compile(r"^--- ([^\t\n ]+)[^\n]*\n\+\+\+ ([^\t\n ]+)[^\n]*\n", re.M)
_OS_NAMES = ("linux", "macos", "windows")


def parse_series_file(series_file: Path) -> list[str]:
    """Parse non-empty patch entries from a GNU Quilt series file."""
    entries: list[str] = []
    for raw in series_file.read_text(encoding="utf-8").splitlines():
        line = raw.split("#", 1)[0].strip()
        if line:
            entries.append(line)
    return entries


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


def _series_patch_paths(patch_root: Path) -> list[Path]:
    paths: list[Path] = []
    for sfile in [
        patch_root / "patches" / "series",
        patch_root / "argentum" / "patches" / "series",
        *[patch_root / "argentum" / "patches" / os_name / "series" for os_name in _OS_NAMES],
    ]:
        if sfile.is_file():
            for rel in parse_series_file(sfile):
                p = sfile.parent / rel
                if p.is_file():
                    paths.append(p)
    return paths


def collect_patch_tree_files(patch_root: Path) -> tuple[set[str], set[str]]:
    """Return `(existing_needed, newly_added)` across upstream and Argentum patch series."""
    all_files: set[str] = set()
    newly_added: set[str] = set()
    for pfile in _series_patch_paths(patch_root):
        for src_f, dst_f, _ in _split_patch_sections(pfile.read_text(encoding="utf-8")):
            if src_f is None and dst_f is not None:
                newly_added.add(dst_f)
            if src_f is not None:
                all_files.add(src_f)
            if dst_f is not None:
                all_files.add(dst_f)
    return all_files - newly_added, newly_added


def _fetch_googlesource_file(url: str) -> str:
    delay = 1.0
    for attempt in range(6):
        try:
            with urllib.request.urlopen(url, timeout=20) as resp:
                return base64.b64decode(resp.read()).decode("utf-8")
        except urllib.error.HTTPError as exc:
            if exc.code == 429 and attempt < 5:
                time.sleep(delay)
                delay *= 2
                continue
            raise


def _load_subrepos_from_deps(chromium_version: str) -> dict[str, tuple[str, str]]:
    deps_url = f"https://chromium.googlesource.com/chromium/src.git/+/{chromium_version}/DEPS?format=TEXT"
    deps_txt = _fetch_googlesource_file(deps_url)
    deps_globals: dict[str, object] = {
        "Var": lambda k: deps_globals["vars"][k],  # type: ignore[index]
        "Str": str,
    }
    exec(deps_txt, deps_globals)  # pylint: disable=exec-used
    subrepos: dict[str, tuple[str, str]] = {}
    vars_dict = deps_globals.get("vars", {})
    for k, v in deps_globals.get("deps", {}).items():  # type: ignore[union-attr]
        u = v if isinstance(v, str) else (v.get("url") if isinstance(v, dict) else None)
        if u and "@" in u and "googlesource.com" in u:
            u = u.format(**vars_dict)  # type: ignore[arg-type]
            rel = k[4:] if k.startswith("src/") else k
            repo_url, rev = u.split("@", 1)
            subrepos[rel] = (repo_url, rev)
    return subrepos


def ensure_pristine_cache(
    repo_root: Path,
    chromium_version: str,
    existing_needed: set[str],
    *,
    explicit_chromium_src: Path | None = None,
    warm_remote: bool = False,
) -> Path | None:
    """Return a directory containing pristine `existing_needed` Chromium files, or None."""
    if explicit_chromium_src is not None:
        if not explicit_chromium_src.is_dir():
            raise RuntimeError(f"Chromium source directory does not exist: {explicit_chromium_src}")
        return explicit_chromium_src

    cache_dir = repo_root / "build" / "patch_check_cache" / chromium_version
    missing = sorted(f for f in existing_needed if not (cache_dir / f).is_file())
    if not missing:
        return cache_dir

    tarball_candidates = [
        repo_root / "build" / "download_cache" / f"chromium-{chromium_version}-lite.tar.xz",
        repo_root / "chromium_download_cache" / f"chromium-{chromium_version}-lite.tar.xz",
    ]
    tarball = next((p for p in tarball_candidates if p.is_file()), None)
    if tarball is not None:
        cache_dir.mkdir(parents=True, exist_ok=True)
        prefix = f"chromium-{chromium_version}/"
        with tempfile.NamedTemporaryFile("w", encoding="utf-8", delete=False) as tf:
            list_file = Path(tf.name)
            for rel in missing:
                tf.write(f"{prefix}{rel}\n")
        try:
            xz_proc = subprocess.Popen(
                ["xz", "-T0", "-dc", str(tarball)],
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
            )
            tar_proc = subprocess.run(
                [
                    "tar",
                    "-xf",
                    "-",
                    "-C",
                    str(cache_dir),
                    "--strip-components=1",
                    "-T",
                    str(list_file),
                ],
                stdin=xz_proc.stdout,
                capture_output=True,
                text=True,
                check=False,
            )
            if xz_proc.stdout is not None:
                xz_proc.stdout.close()
            xz_err = xz_proc.stderr.read().decode("utf-8", errors="replace") if xz_proc.stderr else ""
            xz_rc = xz_proc.wait()
            if xz_rc != 0 or tar_proc.returncode != 0:
                raise RuntimeError(
                    f"Failed extracting pristine files from {tarball}: {tar_proc.stderr.strip() or xz_err.strip()}"
                )
        finally:
            list_file.unlink(missing_ok=True)

        still_missing = [f for f in missing if not (cache_dir / f).is_file()]
        if still_missing:
            raise RuntimeError(f"Tarball {tarball} missing expected files: {still_missing[:5]}")
        return cache_dir

    if not warm_remote:
        return None

    cache_dir.mkdir(parents=True, exist_ok=True)
    subrepos: dict[str, tuple[str, str]] | None = None
    for rel in missing:
        url = f"https://chromium.googlesource.com/chromium/src.git/+/{chromium_version}/{rel}?format=TEXT"
        try:
            content = _fetch_googlesource_file(url)
        except urllib.error.HTTPError as exc:
            if exc.code != 404:
                raise
            if subrepos is None:
                subrepos = _load_subrepos_from_deps(chromium_version)
            content = ""
            found = False
            for prefix, (repo_url, rev) in sorted(subrepos.items(), key=lambda x: -len(x[0])):
                if rel.startswith(prefix + "/"):
                    sub_rel = rel[len(prefix) + 1 :]
                    sub_url = f"{repo_url}/+/{rev}/{sub_rel}?format=TEXT"
                    content = _fetch_googlesource_file(sub_url)
                    found = True
                    break
            if not found:
                raise
        dst = cache_dir / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        dst.write_text(content, encoding="utf-8")

    return cache_dir


def _run_patch_stream(patch_text: str, target_dir: Path) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [
            "patch",
            "-p1",
            "--batch",
            "--ignore-whitespace",
            "-d",
            str(target_dir),
            "--no-backup-if-mismatch",
            "--forward",
        ],
        input=patch_text,
        capture_output=True,
        text=True,
        check=False,
    )


def _copy_needed_files(src_root: Path, dst_root: Path, rel_paths: set[str]) -> list[str]:
    missing: list[str] = []
    for rel in rel_paths:
        src = src_root / rel
        if not src.is_file():
            missing.append(rel)
            continue
        dst = dst_root / rel
        dst.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(src, dst)
    return missing


def _diagnose_patch_chain(
    patch_root: Path,
    chain: list[Path],
    source_dir: Path,
    seed_files: set[str],
    label: str,
) -> str:
    with tempfile.TemporaryDirectory() as tmp:
        tdir = Path(tmp)
        _copy_needed_files(source_dir, tdir, seed_files)
        for pfile in chain:
            res = _run_patch_stream(pfile.read_text(encoding="utf-8"), tdir)
            if res.returncode != 0:
                detail = (res.stdout + "\n" + res.stderr).strip().splitlines()
                msg = " | ".join(detail[-6:]) if detail else f"exit {res.returncode}"
                return f"[{label}] {pfile.relative_to(patch_root)}: {msg}"
    return f"[{label}] patch stream failed"


def validate_patch_root(
    patch_root: Path,
    *,
    repo_root_for_cache: Path,
    explicit_chromium_src: Path | None = None,
    warm_remote: bool = False,
    require_chromium_cache: bool = False,
) -> tuple[list[tuple[str, str]], list[tuple[str, str]]]:
    """Validate Argentum & upstream patch series, headers, hunks, and Chromium application.

    Returns `(passes, failures)` as lists of `(label, detail)`.
    """
    passes: list[tuple[str, str]] = []
    failures: list[tuple[str, str]] = []

    third_party = repo_root_for_cache / "devutils" / "third_party"
    if str(third_party) not in sys.path:
        sys.path.insert(0, str(third_party))
    import unidiff  # pylint: disable=import-error,import-outside-toplevel

    arg_patches = patch_root / "argentum" / "patches"
    series_files = [arg_patches / "series"] + [arg_patches / os_name / "series" for os_name in _OS_NAMES]

    all_referenced: set[str] = set()
    series_errors: list[str] = []
    os_entries: dict[str, list[Path]] = {}

    for sfile in series_files:
        if not sfile.is_file():
            series_errors.append(f"missing series file: {sfile.relative_to(patch_root)}")
            continue
        entries = parse_series_file(sfile)
        if len(entries) != len(set(entries)):
            series_errors.append(f"duplicate entries in {sfile.relative_to(patch_root)}")
        resolved_list: list[Path] = []
        for rel in entries:
            target = sfile.parent / rel
            if not target.is_file():
                series_errors.append(f"missing patch {rel} listed in {sfile.relative_to(patch_root)}")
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
        failures.append(("Argentum patch series", "; ".join(series_errors)))
        return passes, failures
    passes.append(("Argentum patch series", f"{len(all_referenced)} patches across 4 series files"))

    # Parse every patch with unidiff and enforce -p1 path-prefix rules for Argentum patches
    parse_errors: list[str] = []
    patch_dirs = [patch_root / "patches", arg_patches] + [arg_patches / os_name for os_name in _OS_NAMES]
    checked_count = 0
    for pdir in patch_dirs:
        sfile = pdir / "series"
        if not sfile.is_file():
            continue
        is_argentum = pdir != (patch_root / "patches")
        for rel in parse_series_file(sfile):
            pfile = pdir / rel
            checked_count += 1
            text = pfile.read_text(encoding="utf-8")
            if not text.endswith("\n"):
                parse_errors.append(f"{pfile.relative_to(patch_root)}: missing trailing newline")
            try:
                ps = unidiff.PatchSet.from_filename(str(pfile), encoding="utf-8")
                for pf in ps:
                    if is_argentum:
                        if pf.source_file != "/dev/null" and (
                            not pf.source_file.startswith("a/")
                            or pf.source_file.startswith("a/a/")
                            or pf.source_file.startswith("a/b/")
                        ):
                            parse_errors.append(
                                f"{pfile.relative_to(patch_root)}: invalid -p1 source header {pf.source_file!r}"
                            )
                        if pf.target_file != "/dev/null" and (
                            not pf.target_file.startswith("b/")
                            or pf.target_file.startswith("b/b/")
                            or pf.target_file.startswith("b/a/")
                        ):
                            parse_errors.append(
                                f"{pfile.relative_to(patch_root)}: invalid -p1 target header {pf.target_file!r}"
                            )
                    for h in pf:
                        if not h.is_valid():
                            parse_errors.append(f"{pfile.relative_to(patch_root)} ({pf.path}): invalid hunk {h!r}")
            except Exception as exc:  # pylint: disable=broad-except
                parse_errors.append(f"{pfile.relative_to(patch_root)}: {exc}")

    if parse_errors:
        failures.append(("Unified diff hunk validation", "; ".join(parse_errors[:5])))
    else:
        passes.append(("Unified diff hunk validation", f"{checked_count} patches parsed cleanly"))

    # Offline lifecycle & /dev/null inter-patch stacking across linux/macos/windows
    upstream_series = patch_root / "patches" / "series"
    upstream_patches = [patch_root / "patches" / rel for rel in parse_series_file(upstream_series)] if upstream_series.is_file() else []
    stack_errors: list[str] = []
    for os_name in _OS_NAMES:
        chain = upstream_patches + os_entries.get("common", []) + os_entries.get(os_name, [])
        with tempfile.TemporaryDirectory() as tmp:
            tdir = Path(tmp)
            created_files: set[str] = set()
            modified_files: set[str] = set()
            deleted_files: set[str] = set()
            for pfile in chain:
                sections = _split_patch_sections(pfile.read_text(encoding="utf-8"))
                for src_f, dst_f, chunk in sections:
                    rel_patch = pfile.relative_to(patch_root)
                    if src_f is None and dst_f is not None:
                        if dst_f in created_files or dst_f in modified_files:
                            stack_errors.append(f"[{os_name}] {rel_patch}: creates already-existing {dst_f}")
                        created_files.add(dst_f)
                        deleted_files.discard(dst_f)
                    elif src_f is not None and dst_f is None:
                        if src_f in deleted_files:
                            stack_errors.append(f"[{os_name}] {rel_patch}: deletes already-deleted {src_f}")
                        deleted_files.add(src_f)
                    else:
                        target_chk = dst_f or src_f
                        if target_chk and target_chk in deleted_files:
                            stack_errors.append(f"[{os_name}] {rel_patch}: modifies already-deleted {target_chk}")
                        if target_chk:
                            modified_files.add(target_chk)

                    target = dst_f or src_f
                    if target is None or target not in created_files:
                        continue
                    res = _run_patch_stream(chunk, tdir)
                    if res.returncode != 0:
                        detail = (res.stdout + "\n" + res.stderr).strip().splitlines()
                        msg = " | ".join(detail[-4:]) if detail else f"exit {res.returncode}"
                        stack_errors.append(f"[{os_name}] {rel_patch} -> {target}: {msg}")

    if stack_errors:
        failures.append(("Offline inter-patch stacking", "; ".join(stack_errors[:5])))
    else:
        passes.append(("Offline inter-patch stacking", "all newly added files patch cleanly in series order"))

    # Full pristine Chromium patch check (if cache, tarball, --chromium-src, or --warm-patch-cache is available)
    ver_file = patch_root / "chromium_version.txt"
    if not ver_file.is_file():
        return passes, failures
    chromium_version = ver_file.read_text(encoding="utf-8").strip()
    existing_needed, _ = collect_patch_tree_files(patch_root)
    try:
        source_dir = ensure_pristine_cache(
            repo_root_for_cache,
            chromium_version,
            existing_needed,
            explicit_chromium_src=explicit_chromium_src,
            warm_remote=warm_remote,
        )
    except Exception as exc:  # pylint: disable=broad-except
        failures.append(("Chromium pristine patch check", str(exc)))
        return passes, failures

    if source_dir is None:
        if require_chromium_cache:
            failures.append(
                (
                    "Chromium pristine patch check",
                    f"no pristine cache or tarball found for {chromium_version}; run with --warm-patch-cache or --chromium-src",
                )
            )
        return passes, failures

    common_chain = upstream_patches + os_entries.get("common", [])
    with tempfile.TemporaryDirectory() as base_tmp_str:
        base_tmp = Path(base_tmp_str)
        missing_src = _copy_needed_files(source_dir, base_tmp, existing_needed)
        if missing_src:
            failures.append(
                (
                    "Chromium pristine patch check",
                    f"source {source_dir} missing {len(missing_src)} patched file(s): {', '.join(missing_src[:5])}",
                )
            )
            return passes, failures

        combined_common = "\n".join(p.read_text(encoding="utf-8") for p in common_chain)
        common_res = _run_patch_stream(combined_common, base_tmp)
        if common_res.returncode != 0:
            failures.append(
                (
                    "Chromium pristine patch check",
                    _diagnose_patch_chain(patch_root, common_chain, source_dir, existing_needed, "common"),
                )
            )
            return passes, failures

        for os_name in _OS_NAMES:
            os_chain = os_entries.get(os_name, [])
            if not os_chain:
                continue
            with tempfile.TemporaryDirectory() as os_tmp_str:
                os_tmp = Path(os_tmp_str)
                # Seed with common-patched files so OS-specific patches see upstream + common state
                shutil.copytree(base_tmp, os_tmp, dirs_exist_ok=True)
                combined_os = "\n".join(p.read_text(encoding="utf-8") for p in os_chain)
                os_res = _run_patch_stream(combined_os, os_tmp)
                if os_res.returncode != 0:
                    failures.append(
                        (
                            "Chromium pristine patch check",
                            _diagnose_patch_chain(patch_root, os_chain, base_tmp, existing_needed, os_name),
                        )
                    )
                    return passes, failures

    passes.append(
        (
            "Chromium pristine patch check",
            f"all {checked_count} patches apply cleanly across linux/macos/windows on Chromium {chromium_version}",
        )
    )
    return passes, failures


def validate_patches_at_git_tree(
    repo_root: Path,
    tree_oid: str,
    *,
    env: dict[str, str] | None = None,
) -> tuple[list[tuple[str, str]], list[tuple[str, str]]]:
    """Extract `chromium_version.txt`, `patches/`, and `argentum/patches/` from `tree_oid` and validate."""
    has_arg = subprocess.run(
        ["git", "cat-file", "-e", f"{tree_oid}:argentum/patches/series"],
        cwd=repo_root,
        env=env,
        capture_output=True,
        check=False,
    )
    if has_arg.returncode != 0:
        return [], []

    with tempfile.TemporaryDirectory() as tmp_str:
        tmp_dir = Path(tmp_str)
        arch = subprocess.Popen(
            ["git", "archive", tree_oid, "--", "chromium_version.txt", "patches", "argentum/patches"],
            cwd=repo_root,
            env=env,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
        )
        untar = subprocess.run(
            ["tar", "-xf", "-", "-C", str(tmp_dir)],
            stdin=arch.stdout,
            capture_output=True,
            text=True,
            check=False,
        )
        if arch.stdout is not None:
            arch.stdout.close()
        arch_err = arch.stderr.read().decode("utf-8", errors="replace") if arch.stderr else ""
        arch_rc = arch.wait()
        if arch_rc != 0 or untar.returncode != 0:
            raise RuntimeError(f"git archive failed for {tree_oid}: {untar.stderr.strip() or arch_err.strip()}")

        return validate_patch_root(tmp_dir, repo_root_for_cache=repo_root)
