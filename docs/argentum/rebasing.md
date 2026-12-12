# Upstream Sync & Rebasing

Procedure for keeping `master` mirrored to upstream `ungoogled-chromium` and rebasing Argentum branches onto it.

## Rules

- Never commit Argentum changes to `master`; keep `master` strictly fast-forwardable from `upstream/master`.
- Keep commits atomic and additive to minimize conflict surface.

## Steps

1. **Configure the `upstream` remote (one-time)**:

   ```sh
   git remote add upstream https://github.com/ungoogled-software/ungoogled-chromium.git
   ```

2. **Fast-forward `master` to upstream**:

   ```sh
   git fetch upstream
   git checkout master
   git merge --ff-only upstream/master
   ```

3. **Rebase the Argentum branch onto `master`**:

   ```sh
   git checkout <branch>
   git rebase master
   ```

4. **Run post-rebase validation**: Execute the local checks listed in [contributing.md](contributing.md).

## Exceptions

- **Conflicts in `README.md` or `SUPPORT.md`**: During `git rebase master`, `--ours` is upstream (`master`) and `--theirs` is the Argentum commit being replayed. Inspect upstream's diff (`git diff :1:README.md :2:README.md`) for relevant updates, then keep Argentum's version and continue (repeat for `SUPPORT.md` if conflicted):

  ```sh
  git checkout --theirs README.md
  git add README.md
  git rebase --continue
  ```

- **Patch conflicts after a Chromium bump**: Refresh any conflicting Argentum patches using the GNU Quilt workflow in [Upstream Developing & Quilt Workflow](../developing.md).

## Validation Commands

Query [contributing.md](contributing.md) for the exact config, Python, and patch validation commands to run after rebasing.
