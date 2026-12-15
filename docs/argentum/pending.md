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

### 3. Window reuse (one instance per MCP port)
The MCP port is Argentum's entry point and identifies an instance. All profiles that
use MCP port X must live in the same window of the same instance.

Today, launching while port X is taken bumps to the next free port
(`argentum/go/cmd/argentum/main.go:156`, auto-scan up to `MCPMaxPorts=9` from
`DefaultMCPPort` 10787 in `argentum/go/internal/mcp/port.go`) and opens a new instance/window.
What changes:

- Default (no flag): if port X is already served by a live Argentum MCP server, do not bump,
  do not open a new window, do not start a second sidecar. Nothing happens; exit cleanly
  (status 0). Whatever profile the launch asked for belongs to the existing window.
- With an explicit flag (e.g. `--new-instance`; final name to be decided): keep today's
  behavior, i.e. bump to the next free port and open the new instance/window.
- Detection: probe whether port X is held by a live Argentum MCP server (e.g.
  `http://127.0.0.1:X/mcp` or the discovery file), not the user-data-dir. If port X is
  held by something that is not Argentum, keep failing/bumping as decided by the flag.
- Rationale: agents' MCP configs can launch Argentum unconditionally. If an Argentum is
  already on that port, the agent just uses it and nothing new is opened; if none is
  running, the launch starts it. So "nothing happens" means no new window/instance, not
  "no MCP": an `argentum --mcp-stdio` launch must still attach its stdio proxy to the
  running server on port X (and start the instance first only when none is running).
- Related: verify that different profiles on the same port really share one window today
  ("should", per Bruno) and fix it if not.
