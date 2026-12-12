# Upstream Sync & Rebasing

Argentum keeps `master` as a clean mirror of upstream `ungoogled-chromium` and places Argentum changes on separate branch(es) that rebase onto `master`.

## 1. One-Time Remote Setup

Add the upstream `ungoogled-chromium` repository as the `upstream` remote:

```sh
git remote add upstream https://github.com/ungoogled-software/ungoogled-chromium.git
```

## 2. Fast-Forward `master` to Upstream

Never commit Argentum changes directly to `master`. Always keep `master` strictly fast-forwardable from `upstream/master`:

```sh
git fetch upstream
git checkout master
git merge --ff-only upstream/master
```

## 3. Rebase Argentum Branches onto `master`

Switch to your Argentum branch and replay its commits on top of the updated `master`:

```sh
git checkout <branch>
git rebase master
```

## 4. Resolving Conflicts on Intentional Overrides (`README.md`, `SUPPORT.md`)

Because `README.md` and `SUPPORT.md` are intentionally overridden for Argentum, upstream updates to those files can trigger rebase conflicts.

> **Important (`--ours` vs `--theirs` during `git rebase`)**:
> During `git rebase master`, Git checks out `master` (upstream) as the base (`--ours`) and replays each Argentum commit onto it (`--theirs`).
> Therefore, **`--ours` is upstream** and **`--theirs` is Argentum**.

When a conflict occurs in `README.md` or `SUPPORT.md`:

1. Inspect what upstream changed before discarding it (for example, `git diff :1:README.md :2:README.md`) to see if any upstream note or policy update is relevant to Argentum.
2. Keep Argentum's version:
   ```sh
   git checkout --theirs README.md
   git add README.md
   ```
   (Repeat for `SUPPORT.md` if conflicted.)
3. Continue the rebase:
   ```sh
   git rebase --continue
   ```

## 5. Post-Rebase Validation

After the rebase completes:

1. Validate repository configuration, patch ordering, GN flags, and `downloads.ini`:
   ```sh
   ./devutils/validate_config.py
   ```
2. If you have an unpacked Chromium source tree at `build/src` (with domain substitution not yet applied), verify all patches apply cleanly:
   ```sh
   ./devutils/validate_patches.py -l build/src
   ```

## 6. Commit Hygiene Tips

- Keep commits small, focused, and atomic (separate documentation, branding, configuration, and code patches).
- Prefer adding new files (such as docs under `docs/argentum/` or future additive patch sets) instead of modifying existing upstream files.
- Never mix unrelated upstream cleanups into Argentum feature commits.
