package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestStdioProxyFollowsARestartedServer(t *testing.T) {
	var got []string
	serve := func(name string) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodPost {
				return
			}
			var req RPCRequest
			_ = json.NewDecoder(r.Body).Decode(&req)
			got = append(got, name+" "+req.Method+" "+r.Header.Get("Mcp-Session-Id"))
			w.Header().Set("Mcp-Session-Id", "session-"+name)
			_, _ = io.WriteString(w, `{"jsonrpc":"2.0","id":`+string(req.ID)+`,"result":"`+name+`"}`)
		}))
	}
	first, second := serve("a"), serve("b")
	defer second.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	inR, inW := io.Pipe()
	outR, outW := io.Pipe()
	running := ""
	go func() { _ = RunStdioProxy(ctx, inR, outW, first.URL, "", "", func() string { return running }) }()
	replies := bufio.NewScanner(outR)
	call := func(id, method, want string) {
		t.Helper()
		_, _ = io.WriteString(inW, `{"jsonrpc":"2.0","id":`+id+`,"method":"`+method+`"}`+"\n")
		if !replies.Scan() || !strings.Contains(replies.Text(), `"id":`+id) || !strings.Contains(replies.Text(), want) {
			t.Fatalf("%s %s: got %q, want %q", id, method, replies.Text(), want)
		}
	}
	call("1", "initialize", `"a"`)
	first.Close()
	call("2", "tools/list", `"error"`)
	running = second.URL
	call("3", "tools/list", `"b"`)
	want := "a initialize ,b initialize ,b tools/list session-b"
	if s := strings.Join(got, ","); s != want {
		t.Errorf("requests %q, want %q", s, want)
	}
}
