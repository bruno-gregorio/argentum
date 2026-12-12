# Building Argentum

Argentum currently builds with the inherited `ungoogled-chromium` pipeline and tracks its upstream Chromium version and revision in [`chromium_version.txt`](../../chromium_version.txt) and [`revision.txt`](../../revision.txt).

For full details, troubleshooting, and platform-specific requirements, see the [Upstream Building Guide](../building.md) and [Upstream Platform Repositories](../platforms.md).

## Build Pipeline Overview

The build process prepares a Chromium source tree and compiles it in six stages:

### 1. Download and unpack Chromium source

```sh
mkdir -p build/download_cache
./utils/downloads.py retrieve -c build/download_cache -i downloads.ini
./utils/downloads.py unpack -c build/download_cache -i downloads.ini -- build/src
```

### 2. Prune binaries

```sh
./utils/prune_binaries.py build/src pruning.list
```

### 3. Apply patches

```sh
./utils/patches.py apply build/src patches
```

### 4. Substitute domains

```sh
./utils/domain_substitution.py apply -r domain_regex.list -f domain_substitution.list -c build/domsubcache.tar.gz build/src
```

### 5. Bootstrap GN (if not using `depot_tools` or a system GN binary)

```sh
mkdir -p build/src/out/Default
cd build/src
./tools/gn/bootstrap/bootstrap.py --skip-generate-buildfiles -j4 -o out/Default/
```

### 6. Configure GN and build with Ninja

```sh
mkdir -p build/src/out/Default
# NOTE: flags.gn contains only a subset of what is needed to run the build.
cp flags.gn build/src/out/Default/args.gn
cd build/src
# Add any additional platform or local GN flags to out/Default/args.gn before generating.
./out/Default/gn gen out/Default --fail-on-unused-args
ninja -C out/Default chrome chromedriver chrome_sandbox
```

## Notes

- [`flags.gn`](../../flags.gn) provides the shared baseline GN flags; additional platform-specific flags or patches may be required depending on your OS. See [Upstream Platform Repositories](../platforms.md).
- If your build runs out of memory during linking/compilation, reduce Ninja's parallelism with `-j` or add swap space (see [Upstream Building Guide](../building.md)).
