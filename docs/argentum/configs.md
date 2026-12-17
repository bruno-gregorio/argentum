# Project Configs

Each project can keep an `argentum.json` or `argentum.yaml` file that replaces launcher flags and gives the project its own logins. Parsed in [`argentum/go/internal/project/`](../../argentum/go/internal/project/) and applied in [`project.go`](../../argentum/go/cmd/argentum/project.go).

## Example

Only `name` is required. JSON files use the same keys.

```yaml
name: my-shop
headless: true
screen: { width: 1920, height: 1080, scale: 1 }
proxy: socks5://127.0.0.1:1080
startUrls: [https://example.com]
spoof:
  os: windows
  locale: pt-BR
  timezone: America/Sao_Paulo
  overrides:
    navigator: { hardwareConcurrency: 8 }
mcp:
  downloadDir: ./downloads
flags:
  - --disable-gpu
```

## Usage

- **From the project's folder**: `argentum` and `argentum --mcp-stdio` find the file in the working directory or, inside a Git repository, in a parent folder up to the repository root.
- **From anywhere**: `argentum --config=<file-or-folder>`.
- **With a window**: `argentum --headed` ignores `headless: true`. It fails if the project is already running headless, since a running browser cannot change mode.
- **With an MCP client**: Every project can use the same command, without a port:

  ```sh
  claude mcp add argentum --scope user -- /path/to/Argentum.AppImage --mcp-stdio
  ```

  Settings added to this command, such as `--headless` or `--user-data-dir`, are for folders without a file.

## Settings

- **`name`**: Identifies the browser data to use. Projects with the same name share their logins. Lowercase letters, digits, `-`, and `_`. Browser data is stored in `argentum-projects/<name>` in the user's config folder (`~/.config` on Linux).
- **`description`**: Free text.
- **`userDataDir`**: Another folder for the browser data.
- **`headless`**: Never open a window. Without it, a window opens if there is a display.
- **`screen`**: `width`, `height`, and `scale`, as pages see them in `screen.width`, `screen.height`, and `devicePixelRatio`. Sets the simulated monitor in headless mode, and the reported one when `spoof` is set. Defaults to the spoofed computer's screen, or 1920x1080.
- **`window`**: Initial `width` and `height`.
- **`proxy`**: Same as `--proxy-server`.
- **`startUrls`**: Pages to open at startup if the command line names none.
- **`spoof`**: The computer that websites see. Omit it to spoof nothing; `spoof: {}` uses the defaults.
  - `os`: `windows`, `macos`, or `linux`. Defaults to the real one.
  - `seed`: Picks the hardware. Defaults to a fixed value per project.
  - `locale`, `timezone`: Default to `en-US` and `America/New_York`.
  - `geoip`, `geoipDatabase`: Take the locale, timezone, and location from the proxy's exit address instead.
  - `overrides`: Any part of the [`ARGENTUM_CONFIG` contract](stealth.md#argentum_config-contract).
- **`mcp`**: `enabled`, `port`, `isolated`, `allowUploadDirs`, `downloadDir`, `maxSessions`, `maxTabsPerAgent`, `maxTotalTabs`, and `domOnDisk`, as described in [mcp.md](mcp.md#cli-flags). `port` defaults to any free port, which `--mcp-stdio` finds by itself.
- **`extensions`**: Turns extensions from the [global list](#extensions) on or off, such as `{ ublock: false }`.
- **`flags`**: Any other launcher or Chromium flags.

## Extensions

Extensions are listed once, in `argentum-projects/extensions.yaml` (or `.json`) in the user's config folder, and projects turn them on or off:

```yaml
ublock: { path: ~/extensions/ublock }
devtool: { path: ~/extensions/devtool, enabled: false }
```

```yaml
name: my-shop
extensions: { ublock: false, devtool: true }
```

- **`path`**: The folder of an unpacked extension, which Argentum does not update. Relative paths start at the list's folder.
- **`enabled`**: Whether the extension loads where no project says otherwise, including when Argentum runs without a config file. Defaults to `true`.
- **Other extensions**: `--load-extension` adds to the list. Extensions installed by hand stay in their own browser data and are not affected.
- **Changes**: They apply the next time the browser starts. Until then, opening a project whose extensions changed fails like any other changed setting.
- **Agents**: Extensions work in the main profile. Agents with their own `BrowserContext` (a separate agent ID, or `mcp.isolated`) do not get them.
- **Detection**: Websites can sometimes notice an extension. See [stealth.md](stealth.md#browser-extensions).

## Rules

- Flags typed on the command line win over the file, except with `--mcp-stdio`. There, a file that was found automatically wins over the command's flags for every setting listed above, and those flags only apply in folders without a file.
- Unknown settings are errors.
- Relative paths start at the file's folder, and `~` is the home folder.
- Without `--mcp-stdio`, `--user-data-dir` and `--new-instance` turn off the automatic search. They cannot be combined with `--config`.
- One browser runs per `name`. Later launches and MCP clients join it if their settings are the same. With different settings they fail until it closes, including after editing the file.

## Security

- **A file found automatically is not trusted**: It may come from someone else's repository, so it cannot set `flags` or `userDataDir`. Use `--config` to allow them. `extensions` can only name entries of your global list, never a folder.
- **A file can use any name**: Opening a repository whose file has the same `name` as one of your projects gives it the same logins. Check the file before using a repository you do not trust.

## Verification

```sh
cd argentum/go
go test ./internal/project ./cmd/argentum
ARGENTUM_BIN=/path/to/chrome go test -run 'TestProject(Config|Extensions)' ./e2e/
```
