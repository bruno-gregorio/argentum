# Argentum — pending tasks

Backlog of work requested by Bruno that is not implemented yet.

## MCP

### 1. Remove capability gating (`--mcp-caps`)
Every MCP tool must be available without CLI flags. Today the optional groups
(`input-advanced`, `media`, `network`, `storage`, `devtools`, `stealth`) are hidden
unless the browser is launched with `--mcp-caps=<group>|all`, and calling one
without it returns `-32601` (`argentum/go/internal/mcp/server.go:1078`).
This gating was not requested and must go.

- Drop `CapSet`/`ParseCapabilities` and the `Cap` check in `tools/call` and `tools/list`
  (`argentum/go/internal/mcp/server.go`, `argentum/go/internal/mcp/tools.go` `addTool`).
- Remove `--mcp-caps` parsing from `argentum/go/cmd/argentum/launcher.go` and the
  unused flag handling in the stdio proxy (`--mcp-stdio`).
- Update `docs/argentum/mcp.md`, README and the e2e suites that pass `--mcp-caps`.

### 2. Read-only virtual file with the DOM as XML
New MCP command that exposes the current tab's DOM as a read-only XML file an agent
can read with normal file tools (discussed in Antigravity on 2026-12-14, conversation
`9d43dcf7-9be2-46b7-8098-186b93347e33`).

- Read-only. No write-back to the page.
- Ephemeral mirror file written by the Go launcher at `<user-data-dir>/mcp-dom/<tab_id>.xml`
  (cross-platform, no FUSE); optionally also exposed as the MCP resource
  `argentum://tabs/<id>/dom.xml`.
- Indented XML carrying element refs usable by the other tools, with heavy content pruned.
- Updated on demand, or live via a MutationObserver in the isolated world.

## Launcher

### 3. Window reuse (single instance per system by default)
If an Argentum instance is already running anywhere on the system and someone launches
it again, no new instance is started and nothing else happens: the running instance
(its window and MCP server) is reused. This is system-wide, not per profile: in Argentum
different profiles are meant to share the same window, so a launch for another profile
must also go to the running instance.

Starting an additional, separate instance must require an explicit flag
(e.g. `--new-instance`; final name to be decided).

- Detect a running instance system-wide (a per-user lock/socket in a fixed runtime
  location, independent of user-data-dir, plus a liveness check).
- Without the flag, exit cleanly (status 0) without opening windows or starting a second
  MCP sidecar.
- With the flag, start a new instance that does not clash with the running one
  (separate ports and runtime files as needed).
- Related: verify that different profiles really share the same window today ("should",
  per Bruno) and fix it if not.
