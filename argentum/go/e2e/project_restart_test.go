package e2e

import (
	"bufio"
	"context"
	"io"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// A client that stays connected goes on after its project's browser was restarted on another port.
func TestProjectRestartKeepsClientsConnected(t *testing.T) {
	userConfigRoot = isolateUserConfigDir(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	p := newProject(t, "project-restart", "")
	old := p.start(ctx)

	cmd := exec.CommandContext(ctx, resolveArgentumLauncherBinary(t), "--mcp-stdio", "--argentum-chrome-bin="+resolveBrowserBinary(t), "--no-sandbox")
	cmd.Dir = p.dir
	in, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { _ = in.Close(); _ = cmd.Wait() }()
	lines := bufio.NewScanner(out)
	lines.Buffer(nil, 4<<20)
	call := func(id, method, params string) string {
		t.Helper()
		_, _ = io.WriteString(in, `{"jsonrpc":"2.0","id":`+id+`,"method":"`+method+`","params":`+params+"}\n")
		for lines.Scan() {
			if strings.Contains(lines.Text(), `"id":`+id) {
				return lines.Text()
			}
		}
		t.Fatalf("no answer to %s", method)
		return ""
	}
	call("1", "initialize", `{"protocolVersion":"2025-03-26","capabilities":{},"clientInfo":{"name":"t","version":"0"}}`)

	p.stop()
	if got := call("2", "tools/call", `{"name":"tab_create","arguments":{}}`); !strings.Contains(got, `"error"`) {
		t.Fatalf("a stopped browser answered: %s", got)
	}
	if next := p.start(ctx); next.Discovery.Port == old.Discovery.Port {
		t.Logf("the new browser has the same port, %d", old.Discovery.Port)
	}
	if got := call("3", "tools/call", `{"name":"tab_create","arguments":{}}`); !strings.Contains(got, "tab_id") {
		t.Fatalf("after the restart: %s", got)
	}
}
