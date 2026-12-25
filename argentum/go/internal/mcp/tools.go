package mcp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/input"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/media"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// queryAttributes are the attributes that dom_query returns, as a JavaScript array.
const queryAttributes = `["name","type","role","placeholder","title","alt","href","src","for","disabled","aria-label","aria-checked","aria-expanded","aria-selected","aria-disabled","data-testid"]`

func (s *Server) addTool(name, desc string, schema map[string]any, fn func(context.Context, *mcpSession, map[string]any) (ToolCallResult, error)) {
	if s.toolMap == nil {
		s.toolMap = make(map[string]toolEntry)
	}
	if schema == nil {
		schema = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	describeParams(name, schema)
	te := toolEntry{
		Def: ToolDef{
			Name:        name,
			Description: desc,
			InputSchema: schema,
		},
		Handler: fn,
	}
	s.tools = append(s.tools, te)
	s.toolMap[name] = te
}

func jsonResult(v any) ToolCallResult {
	b, _ := json.MarshalIndent(v, "", "  ")
	return ToolCallResult{
		Content:           []ContentBlock{{Type: "text", Text: string(b)}},
		StructuredContent: v,
	}
}

func argStr(args map[string]any, key string) string {
	v, _ := args[key].(string)
	return v
}

func argBool(args map[string]any, key string) (bool, bool) {
	v, ok := args[key].(bool)
	return v, ok
}

func argFloat(args map[string]any, key string) (float64, bool) {
	switch v := args[key].(type) {
	case float64:
		return v, true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	default:
		return 0, false
	}
}

func argInt(args map[string]any, key string) (int, bool) {
	switch v := args[key].(type) {
	case float64:
		return int(v), true
	case int:
		return v, true
	case int64:
		return int(v), true
	default:
		return 0, false
	}
}

func argStrSlice(args map[string]any, key string) []string {
	raw, ok := args[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		if str, ok := item.(string); ok {
			out = append(out, str)
		}
	}
	return out
}

// checkStreamAccess refuses streams of other agents' tabs. Unknown streams pass: their tools report them.
func (s *Server) checkStreamAccess(ms *mcpSession, streamID string) error {
	tabID, startedBy, ok := s.media.StreamOwner(streamID)
	if !ok {
		return nil
	}
	_, err := s.sessions.GetTabForAgent(tabID, ms.AgentID, ms.IsAdmin)
	if errors.Is(err, session.ErrTabNotFound) && startedBy == ms.AgentID {
		return nil
	}
	return err
}

// resolveTab returns the tab named by tab_id, or the newest one of the session or else of the agent.
func (s *Server) resolveTab(ctx context.Context, ms *mcpSession, args map[string]any) (*session.Tab, error) {
	tabID := argStr(args, "tab_id")
	if tabID != "" {
		return s.sessions.GetTabForAgent(tabID, ms.AgentID, ms.IsAdmin)
	}
	tabs := s.sessions.ListTabs(ms.AgentID, ms.SessionKey, ms.IsAdmin)
	if len(tabs) > 0 {
		return s.sessions.GetTabForAgent(tabs[len(tabs)-1].ID, ms.AgentID, ms.IsAdmin)
	}
	tabs = s.sessions.ListTabs(ms.AgentID, "", ms.IsAdmin)
	if len(tabs) > 0 {
		return s.sessions.GetTabForAgent(tabs[len(tabs)-1].ID, ms.AgentID, ms.IsAdmin)
	}
	return s.sessions.CreateTab(ctx, ms.AgentID, ms.SessionKey, "about:blank")
}

// checkSelector returns an error for a CSS selector that the page cannot parse.
func (s *Server) checkSelector(ctx context.Context, tab *session.Tab, selector string) error {
	if selector == "" || s.browser == nil {
		return nil
	}
	sel, _ := json.Marshal(selector)
	raw, err := s.evalIsolated(ctx, tab, fmt.Sprintf(`(() => { try { document.createDocumentFragment().querySelector(%s); return ""; } catch (e) { return e.message; } })()`, sel))
	if err != nil {
		return err
	}
	var msg string
	if json.Unmarshal(raw, &msg) == nil && msg != "" {
		return fmt.Errorf("invalid selector %q: %s", selector, msg)
	}
	return nil
}

func (s *Server) tabViewport(ctx context.Context, tab *session.Tab) (float64, float64) {
	if s.browser == nil {
		return 1280, 720
	}
	rt := s.runtimeFor(tab.ID)
	rt.mu.Lock()
	if rt.vpW > 0 && rt.vpH > 0 && time.Since(rt.vpAt) < 250*time.Millisecond {
		w, h := rt.vpW, rt.vpH
		rt.mu.Unlock()
		return w, h
	}
	lastW, lastH := rt.vpW, rt.vpH
	rt.mu.Unlock()
	if s.dialogOpen(tab.ID) { // The page cannot answer, so use the last size it gave.
		if lastW > 0 && lastH > 0 {
			return lastW, lastH
		}
		return 1280, 720
	}

	raw, err := s.evalIsolated(ctx, tab, `JSON.stringify({w: window.innerWidth, h: window.innerHeight})`)
	if err != nil {
		return 1280, 720
	}
	var str string
	if json.Unmarshal(raw, &str) == nil && str != "" {
		var vp struct {
			W float64 `json:"w"`
			H float64 `json:"h"`
		}
		if json.Unmarshal([]byte(str), &vp) == nil && vp.W > 0 && vp.H > 0 {
			rt.mu.Lock()
			rt.vpW = vp.W
			rt.vpH = vp.H
			rt.vpAt = time.Now()
			rt.mu.Unlock()
			return vp.W, vp.H
		}
	}
	return 1280, 720
}

func (s *Server) evalIsolated(ctx context.Context, tab *session.Tab, expr string) (json.RawMessage, error) {
	if s.ctrl != nil && s.ctrl.Available() {
		if raw, err := s.ctrl.ExecuteInIsolatedWorld(ctx, tab.TargetID, expr); err == nil {
			return raw, nil
		}
	}
	if s.browser == nil {
		return json.RawMessage(`null`), nil
	}
	return s.evalIsolatedAwait(ctx, tab, expr)
}

// evalIsolatedAwait is evalIsolated for expressions that may return a promise or throw, which the
// control bridge reports as {} and null.
func (s *Server) evalIsolatedAwait(ctx context.Context, tab *session.Tab, expr string) (json.RawMessage, error) {
	main := pageFrame{id: tab.TargetID, session: tab.SessionID}
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := s.sendFrame(ctx, tab.SessionID, "Page.getFrameTree", nil, &tree); err == nil && tree.FrameTree.Frame.ID != "" {
		main.id = tree.FrameTree.Frame.ID
	}
	world, err := s.frameWorld(ctx, main)
	if err != nil {
		return nil, err
	}
	raw, err := s.evaluate(ctx, tab.SessionID, map[string]any{"expression": expr, "contextId": world})
	if err == nil && len(raw) == 0 {
		return json.RawMessage(`null`), nil
	}
	return raw, err
}

type boxBounds struct {
	X       float64 `json:"x"`
	Y       float64 `json:"y"`
	Width   float64 `json:"width"`
	Height  float64 `json:"height"`
	CenterX float64 `json:"center_x"`
	CenterY float64 `json:"center_y"`
	PctX    float64 `json:"percent_x"`
	PctY    float64 `json:"percent_y"`
	PctW    float64 `json:"percent_width"`
	PctH    float64 `json:"percent_height"`
}

// resolveElementBox finds an element by ref or CSS selector, in the page or its iframes, and returns
// its box in page coordinates.
func (s *Server) resolveElementBox(ctx context.Context, tab *session.Tab, ref, selector string) (boxBounds, nodeRef, error) {
	node, err := s.findElement(ctx, tab, ref, selector)
	if err != nil {
		return boxBounds{}, node, err
	}
	box, err := s.nodeBox(ctx, tab, node)
	if err != nil {
		return boxBounds{}, node, err
	}
	vpW, vpH := s.tabViewport(ctx, tab)
	box.CenterX, box.CenterY = box.X+box.Width/2, box.Y+box.Height/2
	box.PctX, box.PctY = (box.CenterX/vpW)*100.0, (box.CenterY/vpH)*100.0
	box.PctW, box.PctH = (box.Width/vpW)*100.0, (box.Height/vpH)*100.0
	return box, node, nil
}

// nodeBox returns the position and size of a node in page coordinates, without the other fields.
func (s *Server) nodeBox(ctx context.Context, tab *session.Tab, node nodeRef) (boxBounds, error) {
	quad, err := s.nodeQuad(ctx, tab, node)
	if err != nil {
		return boxBounds{}, err
	}
	return quadBounds(quad), nil
}

func (s *Server) registerTools() {
	s.registerSessionAndTabTools()
	s.registerNavigationAndInspectionTools()
	s.registerInputTools()
	s.registerDialogAndTransferTools()
	s.registerMediaTools()
	s.registerOptionalCapTools()
}

func (s *Server) registerSessionAndTabTools() {
	s.addTool("session_create", "Switch this connection to an agent and task, creating them if needed. Only needed to change agent, use a proxy, or import state: other tools create your session by themselves.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent_id":    map[string]any{"type": "string"},
			"session_key": map[string]any{"type": "string"},
			"proxy":       map[string]any{"type": "string"},
			"state_json":  map[string]any{"type": "string"},
			"isolated":    map[string]any{"type": "boolean"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		agentID := argStr(args, "agent_id")
		if agentID == "" {
			agentID = ms.AgentID
		} else if !ms.IsAdmin && agentID != ms.AgentID {
			ms.AgentID = agentID
		}
		sessKey := argStr(args, "session_key")
		if sessKey == "" {
			sessKey = ms.SessionKey
		} else {
			ms.SessionKey = sessKey
		}
		var isoPtr *bool
		if iso, ok := argBool(args, "isolated"); ok {
			isoPtr = &iso
		}
		ac, ts, err := s.sessions.EnsureSessionWithIsolation(ctx, agentID, sessKey, argStr(args, "proxy"), isoPtr)
		if err != nil {
			return ToolCallResult{}, err
		}
		if rawState := argStr(args, "state_json"); rawState != "" {
			var st session.ExportedState
			if err := json.Unmarshal([]byte(rawState), &st); err != nil {
				return ToolCallResult{}, fmt.Errorf("invalid state_json: %w", err)
			}
			if err := s.sessions.ImportState(ctx, agentID, st); err != nil {
				return ToolCallResult{}, err
			}
		}
		return jsonResult(map[string]any{"agent": ac, "session": ts}), nil
	})

	s.addTool("session_list", "List your sessions (one per task) with their tabs.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"agent_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		aid := ms.AgentID
		if ms.IsAdmin && argStr(args, "agent_id") != "" {
			aid = argStr(args, "agent_id")
		}
		return jsonResult(map[string]any{"sessions": s.sessions.ListSessions(aid, ms.IsAdmin)}), nil
	})

	s.addTool("session_close", "Close a task's tabs, or with no session_key everything of an agent.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"agent_id":    map[string]any{"type": "string"},
			"session_key": map[string]any{"type": "string"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		aid := argStr(args, "agent_id")
		if aid == "" {
			aid = ms.AgentID
		}
		if !ms.IsAdmin && aid != ms.AgentID {
			return ToolCallResult{}, session.ErrAccessDenied
		}
		skey := argStr(args, "session_key")
		closed, err := s.sessions.CloseSession(ctx, aid, skey)
		if err != nil {
			return ToolCallResult{}, err
		}
		for _, tid := range closed {
			s.events.ClearTab(tid)
			s.media.StopVideoForTab(tid)
			s.media.StopAudioForTab(tid)
			s.clearTabDOMMirror(tid)
			s.forgetFrames(tid)
		}
		return jsonResult(map[string]any{"closed_tab_ids": closed}), nil
	})

	s.addTool("session_export_state", "Export your cookies, and the localStorage of the site open in one of your tabs.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"agent_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		aid := argStr(args, "agent_id")
		if aid == "" {
			aid = ms.AgentID
		}
		if !ms.IsAdmin && aid != ms.AgentID {
			return ToolCallResult{}, session.ErrAccessDenied
		}
		st, err := s.sessions.ExportState(ctx, aid)
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(st), nil
	})

	s.addTool("session_import_state", "Import cookies, and localStorage into the site open in one of your tabs.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"agent_id": map[string]any{"type": "string"}, "state_json": map[string]any{"type": "string"}},
		"required":   []string{"state_json"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		aid := argStr(args, "agent_id")
		if aid == "" {
			aid = ms.AgentID
		}
		if !ms.IsAdmin && aid != ms.AgentID {
			return ToolCallResult{}, session.ErrAccessDenied
		}
		var st session.ExportedState
		if err := json.Unmarshal([]byte(argStr(args, "state_json")), &st); err != nil {
			return ToolCallResult{}, err
		}
		if err := s.sessions.ImportState(ctx, aid, st); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"imported": true, "agent_id": aid}), nil
	})

	s.addTool("tabs_list", "List your tabs, oldest first. Includes pages that your tabs opened, such as popups.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"session_key": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tabs := s.sessions.ListTabs(ms.AgentID, argStr(args, "session_key"), ms.IsAdmin)
		return jsonResult(map[string]any{"tabs": tabs}), nil
	})

	s.addTool("tab_create", "Open a page in a new tab, wait up to 15 seconds until the document is parsed, and return its tab_id.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"url": map[string]any{"type": "string"}, "session_key": map[string]any{"type": "string"}, "isolated": map[string]any{"type": "boolean"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		skey := argStr(args, "session_key")
		if skey == "" {
			skey = ms.SessionKey
		}
		var isoPtr *bool
		if iso, ok := argBool(args, "isolated"); ok {
			isoPtr = &iso
		}
		tab, err := s.sessions.CreateTabWithIsolation(ctx, ms.AgentID, skey, argStr(args, "url"), isoPtr)
		if err != nil {
			return ToolCallResult{}, err
		}
		if err := s.waitParsed(ctx, tab, nil); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(tab), nil
	})

	s.addTool("tab_close", "Close a tab and release its held keys and media streams.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
		"required":   []string{"tab_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tid := argStr(args, "tab_id")
		tb, err := s.sessions.GetTabForAgent(tid, ms.AgentID, ms.IsAdmin)
		if err != nil {
			return ToolCallResult{}, err
		}
		_, _ = s.input.ReleaseAllKeys(ctx, input.TabRef{TabID: tb.ID, TargetID: tb.TargetID, CDPSessionID: tb.SessionID})
		s.cleanUpTab(tid)
		if err := s.sessions.CloseTab(ctx, tid, ms.AgentID, ms.IsAdmin); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"closed": tid}), nil
	})

	s.addTool("tab_activate", "Bring a tab to the front of its window. Not needed for using it: tabs work the same in the background.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
		"required":   []string{"tab_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser != nil {
			if err := s.browser.ActivateTarget(ctx, tab.TargetID); err != nil {
				return ToolCallResult{}, err
			}
		}
		return jsonResult(map[string]any{"activated": tab.ID}), nil
	})

	s.addTool("tab_transfer", "Give a tab to another agent. The page keeps the logins it has.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "to_agent_id": map[string]any{"type": "string"}, "to_session_key": map[string]any{"type": "string"}},
		"required":   []string{"tab_id", "to_agent_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tb, err := s.sessions.TransferTab(ctx, argStr(args, "tab_id"), ms.AgentID, argStr(args, "to_agent_id"), argStr(args, "to_session_key"), ms.IsAdmin)
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(tb), nil
	})

	s.addTool("tab_lock", "Keep admins from using a tab for a while. Other agents cannot use your tabs anyway, and clients with your agent ID still can.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "ttl_ms": map[string]any{"type": "integer"}},
		"required":   []string{"tab_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		ttlMs, _ := argInt(args, "ttl_ms")
		if ttlMs <= 0 {
			ttlMs = 30000
		}
		exp, err := s.sessions.LockTab(argStr(args, "tab_id"), ms.AgentID, ms.IsAdmin, time.Duration(ttlMs)*time.Millisecond)
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": argStr(args, "tab_id"), "locked_by": ms.AgentID, "expires_at": exp}), nil
	})

	s.addTool("tab_unlock", "Release an exclusive lock on a tab.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
		"required":   []string{"tab_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		if err := s.sessions.UnlockTab(argStr(args, "tab_id"), ms.AgentID, ms.IsAdmin); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"unlocked": argStr(args, "tab_id")}), nil
	})
}

func (s *Server) registerNavigationAndInspectionTools() {
	s.addTool("navigate", "Open a URL in a tab, and wait until the document is parsed. Returns the page's HTTP status, or auth_required if the site asks for an HTTP login. If the current page asks to confirm leaving, returns at once with that dialog in pending_events, and the navigation goes on once you accept it.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "url": map[string]any{"type": "string"}, "wait_until": map[string]any{"type": "string"}},
		"required":   []string{"url"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		u := argStr(args, "url")
		var auth *events.Event
		status := 0
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			if s.browser == nil {
				return nil
			}
			raw, err := s.browser.Send(ctx, t.SessionID, "Page.navigate", map[string]any{"url": u})
			if err != nil {
				return err
			}
			var res struct {
				ErrorText string `json:"errorText"`
			}
			if json.Unmarshal(raw, &res) == nil && res.ErrorText != "" {
				if res.ErrorText == "net::ERR_INVALID_AUTH_CREDENTIALS" {
					if ev, ok := s.waitPendingAuth(ctx, t.AgentID, t.ID); ok {
						auth = &ev
						return nil
					}
				}
				return fmt.Errorf("navigation error: %s", res.ErrorText)
			}
			s.sessions.UpdateTabMeta(t.ID, func(tb *session.Tab) { tb.URL = u })
			if argStr(args, "wait_until") != "commit" {
				if err := s.waitParsed(ctx, t, nil); err != nil {
					return err
				}
				if r, err := s.evalIsolated(ctx, t, `(performance.getEntriesByType("navigation")[0] || {}).responseStatus || 0`); err == nil {
					_ = json.Unmarshal(r, &status)
				}
			}
			return nil
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		if auth != nil {
			return jsonResult(map[string]any{
				"tab_id": tab.ID, "url": u, "auth_required": true, "auth_id": auth.ID,
				"origin": auth.Data["origin"], "realm": auth.Data["realm"],
				"hint": "Call auth_respond; the page then reloads.",
			}), nil
		}
		out := map[string]any{"tab_id": tab.ID, "url": u}
		if status > 0 {
			out["status"] = status
		}
		return jsonResult(out), nil
	})

	s.addTool("go_back", "Go back in the tab's history, and wait up to 15 seconds until that document is parsed.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if err := s.moveInHistory(ctx, tab, -1); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "ok": true}), nil
	})

	s.addTool("go_forward", "Go forward in the tab's history, and wait up to 15 seconds until that document is parsed.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if err := s.moveInHistory(ctx, tab, 1); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "ok": true}), nil
	})

	s.addTool("reload", "Reload the current page, and wait up to 15 seconds until the new document is parsed.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "ignore_cache": map[string]any{"type": "boolean"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser != nil {
			ignoreCache, _ := argBool(args, "ignore_cache")
			old := s.documentID(ctx, tab)
			_, err = s.browser.Send(ctx, tab.SessionID, "Page.reload", map[string]any{"ignoreCache": ignoreCache})
			if err != nil {
				return ToolCallResult{}, err
			}
			if err := s.waitParsed(ctx, tab, func() bool { id := s.documentID(ctx, tab); return id != "" && id != old }); err != nil {
				return ToolCallResult{}, err
			}
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "reloaded": true}), nil
	})

	s.addTool("wait_for", "Wait for a CSS selector or visible text, in the page or its iframes, or just for duration_ms.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id":      map[string]any{"type": "string"},
			"text":        map[string]any{"type": "string"},
			"selector":    map[string]any{"type": "string"},
			"duration_ms": map[string]any{"type": "integer"},
			"timeout_ms":  map[string]any{"type": "integer"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		if d, ok := argInt(args, "duration_ms"); ok && d > 0 && argStr(args, "text") == "" && argStr(args, "selector") == "" {
			if argStr(args, "tab_id") != "" {
				if _, err := s.resolveTab(ctx, ms, args); err != nil {
					return ToolCallResult{}, err
				}
			}
			select {
			case <-ctx.Done():
				return ToolCallResult{}, ctx.Err()
			case <-time.After(time.Duration(d) * time.Millisecond):
				return jsonResult(map[string]any{"waited_ms": d}), nil
			}
		}
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		timeoutMs, _ := argInt(args, "timeout_ms")
		if timeoutMs <= 0 {
			timeoutMs = 10000
		}
		deadline := time.Now().Add(time.Duration(timeoutMs) * time.Millisecond)
		txt := argStr(args, "text")
		sel := argStr(args, "selector")
		if err := s.checkSelector(ctx, tab, sel); err != nil {
			return ToolCallResult{}, err
		}
		for {
			var expr string
			if sel != "" {
				b, _ := json.Marshal(sel)
				expr = fmt.Sprintf(`Boolean(document.querySelector(%s))`, string(b))
			} else if txt != "" {
				b, _ := json.Marshal(txt)
				expr = fmt.Sprintf(`Boolean(document.body && document.body.innerText.includes(%s))`, string(b))
			} else {
				return jsonResult(map[string]any{"ok": true}), nil
			}
			pollCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
			found := s.trueInAnyFrame(pollCtx, tab, expr)
			cancel()
			if found {
				return jsonResult(map[string]any{"found": true}), nil
			}
			if time.Now().After(deadline) {
				return ToolCallResult{}, fmt.Errorf("wait_for timed out after %dms", timeoutMs)
			}
			select {
			case <-ctx.Done():
				return ToolCallResult{}, ctx.Err()
			case <-time.After(50 * time.Millisecond):
			}
		}
	})

	s.addTool("page_snapshot", "List the page's content as an accessibility tree, with a ref for each element to use in other tools. Checked boxes and radio buttons end with checked, or checked=mixed, and selected options and tabs with selected. Replaces the refs of the tab's previous snapshot. The content of each iframe is indented below it.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "include_boxes": map[string]any{"type": "boolean"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser == nil {
			return jsonResult(map[string]any{"snapshot": "", "refs": 0}), nil
		}
		boxes, _ := argBool(args, "include_boxes")
		lines, refs, err := s.snapshot(ctx, tab, boxes)
		if err != nil {
			return ToolCallResult{}, err
		}
		rt := s.runtimeFor(tab.ID)
		rt.mu.Lock()
		rt.refs = refs
		rt.mu.Unlock()

		return jsonResult(map[string]any{
			"tab_id":   tab.ID,
			"refs":     len(refs),
			"snapshot": strings.Join(lines, "\n"),
		}), nil
	})

	s.addTool("dom_mirror", "Write the tab's DOM to a read-only indented XML file and return its path. To act on an element you find there, pass a CSS selector for it, or take a page_snapshot for refs. The content of each iframe is nested in its tag. Form fields have their current value, checked, and selected attributes, not the ones the page started with.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id": map[string]any{"type": "string"},
			"action": map[string]any{"type": "string"},
			"live":   map[string]any{"type": "boolean"},
			"prune":  map[string]any{"type": "boolean"},
			"all":    map[string]any{"type": "boolean"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		action := strings.ToLower(strings.TrimSpace(argStr(args, "action")))
		if action == "" {
			action = "sync"
		}
		switch action {
		case "clear", "close", "stop":
			if clearAll, _ := argBool(args, "all"); clearAll {
				tabs := s.sessions.ListTabs(ms.AgentID, "", ms.IsAdmin)
				cleared := make([]string, 0, len(tabs))
				for _, tb := range tabs {
					if s.clearTabDOMMirror(tb.ID) != "" {
						cleared = append(cleared, tb.ID)
					}
				}
				return jsonResult(map[string]any{"cleared_tab_ids": cleared}), nil
			}
			tab, err := s.resolveTab(ctx, ms, args)
			if err != nil {
				return ToolCallResult{}, err
			}
			removedPath := s.clearTabDOMMirror(tab.ID)
			return jsonResult(map[string]any{"tab_id": tab.ID, "cleared": true, "removed_path": removedPath}), nil
		case "sync":
			tab, err := s.resolveTab(ctx, ms, args)
			if err != nil {
				return ToolCallResult{}, err
			}
			prune := true
			if p, ok := argBool(args, "prune"); ok {
				prune = p
			}
			var livePtr *bool
			if lv, ok := argBool(args, "live"); ok {
				livePtr = &lv
			}
			meta, _, err := s.syncTabDOMMirror(ctx, tab, prune, livePtr)
			if err != nil {
				return ToolCallResult{}, err
			}
			return jsonResult(meta), nil
		default:
			return ToolCallResult{}, fmt.Errorf("unsupported dom_mirror action %q (expected sync or clear)", action)
		}
	})

	s.addTool("dom_query", "List elements that match a CSS selector, in the page and its iframes, with their tag, id, text, main attributes, position, and whether they are visible. The text of a form field is its value. Text over 200 characters is cut, and marked with text_truncated.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}},
		"required":   []string{"selector"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		limit, _ := argInt(args, "limit")
		if limit <= 0 {
			limit = 20
		}
		if err := s.checkSelector(ctx, tab, argStr(args, "selector")); err != nil {
			return ToolCallResult{}, err
		}
		selJSON, _ := json.Marshal(argStr(args, "selector"))
		expr := fmt.Sprintf(`JSON.stringify(Array.from(document.querySelectorAll(%s)).slice(0,%d).map(el => {
			const text = (/^(INPUT|TEXTAREA|SELECT)$/.test(el.tagName) ? el.value : el.innerText) || '';
			const attributes = {};
			for (const name of %s) {
				if (el.hasAttribute(name)) attributes[name] = el.getAttribute(name).slice(0, 200);
			}
			const box = el.getBoundingClientRect();
			return {
				tag: el.tagName.toLowerCase(),
				id: el.id || '',
				attributes,
				visible: box.width > 0 && box.height > 0 && el.checkVisibility({visibilityProperty: true}),
				checked: /^(checkbox|radio)$/.test(el.type) ? el.checked : undefined,
				text: text.slice(0, 200),
				text_truncated: text.length > 200 || undefined,
				rect: box
			};
		}))`, string(selJSON), limit, queryAttributes)
		elements := []map[string]any{}
		err = s.evalStringInFrames(ctx, tab, expr, func(f pageFrame, text []byte) bool {
			var found []map[string]any
			_ = json.Unmarshal(text, &found)
			for _, el := range found {
				if f.owner != "" {
					el["frame_url"] = f.url
					s.moveRectToPage(ctx, tab, f, el)
				}
				elements = append(elements, el)
			}
			return len(elements) < limit
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"elements": elements[:min(len(elements), limit)]}), nil
	})

	s.addTool("element_box", "Return element bounding box in both CSS pixels and viewport percentages.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		box, _, err := s.resolveElementBox(ctx, tab, argStr(args, "ref"), argStr(args, "selector"))
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(box), nil
	})

	s.addTool("eval_js", "Evaluate JavaScript in a tab and return its value. By default it runs in an isolated world: it can use the DOM, but not the page's variables, and the page cannot notice it.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "expression": map[string]any{"type": "string"}, "world": map[string]any{"type": "string"}, "frame": map[string]any{"type": "string"}},
		"required":   []string{"expression"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		expr := argStr(args, "expression")
		var val json.RawMessage
		if frame := argStr(args, "frame"); frame != "" {
			val, err = s.evalInNamedFrame(ctx, tab, frame, expr, strings.EqualFold(argStr(args, "world"), "page"))
			if err != nil {
				return ToolCallResult{}, err
			}
		} else if strings.EqualFold(argStr(args, "world"), "page") && s.browser != nil {
			raw, err := s.browser.Send(ctx, tab.SessionID, "Runtime.evaluate", map[string]any{
				"expression":    expr,
				"awaitPromise":  true,
				"returnByValue": true,
			})
			if err != nil {
				return ToolCallResult{}, err
			}
			var r struct {
				Result struct {
					Value json.RawMessage `json:"value"`
				} `json:"result"`
				ExceptionDetails any `json:"exceptionDetails"`
			}
			if err := json.Unmarshal(raw, &r); err != nil {
				return ToolCallResult{}, err
			}
			if r.ExceptionDetails != nil {
				b, _ := json.Marshal(r.ExceptionDetails)
				return ToolCallResult{}, fmt.Errorf("js exception: %s", string(b))
			}
			val = r.Result.Value
		} else {
			if s.browser != nil {
				val, err = s.evalIsolatedAwait(ctx, tab, expr)
			} else {
				val, err = s.evalIsolated(ctx, tab, expr)
			}
			if err != nil {
				return ToolCallResult{}, err
			}
		}
		var decoded any
		_ = json.Unmarshal(val, &decoded)
		return jsonResult(map[string]any{"value": decoded}), nil
	})

	s.addTool("screenshot", "Capture the visible part of a tab, the full page, an element, or an area. A point x,y of the viewport is at ((x - origin.x) * scale_x, (y - origin.y) * scale_y) in the image. The open list of a <select> is not part of the page and does not show: choose with ArrowDown, ArrowUp, and Enter.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id":             map[string]any{"type": "string"},
			"format":             map[string]any{"type": "string"},
			"quality":            map[string]any{"type": "integer"},
			"resolution":         map[string]any{"type": "string"},
			"full_page":          map[string]any{"type": "boolean"},
			"element_ref":        map[string]any{"type": "string"},
			"selector":           map[string]any{"type": "string"},
			"clip":               map[string]any{"type": "object"},
			"max_width":          map[string]any{"type": "integer"},
			"max_height":         map[string]any{"type": "integer"},
			"optimize_for_speed": map[string]any{"type": "boolean"},
			"return_mode":        map[string]any{"type": "string"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		format := strings.ToLower(strings.TrimSpace(argStr(args, "format")))
		if format == "" {
			format = "webp"
		}
		if format == "jpg" {
			format = "jpeg"
		}
		if format != "webp" && format != "png" && format != "jpeg" {
			return ToolCallResult{}, fmt.Errorf("unsupported screenshot format %q (expected webp, png, or jpeg)", format)
		}
		quality, _ := argInt(args, "quality")
		if quality <= 0 {
			quality = 80
		}
		fullPage, _ := argBool(args, "full_page")
		optSpeed, _ := argBool(args, "optimize_for_speed")
		maxW, _ := argInt(args, "max_width")
		maxH, _ := argInt(args, "max_height")
		resolution := argStr(args, "resolution")

		s.awaitPaint(ctx, tab)
		vpW, vpH := s.tabViewport(ctx, tab)
		if resolution != "" || maxW > 0 || maxH > 0 {
			rw, rh, rerr := media.ResolutionDims(resolution, maxW, maxH, int(vpW), int(vpH))
			if rerr != nil {
				return ToolCallResult{}, rerr
			}
			maxW, maxH = rw, rh
		}
		elRef := argStr(args, "element_ref")
		sel := argStr(args, "selector")
		clipMap, hasClipMap := args["clip"].(map[string]any)
		hasExplicitClip := elRef != "" || sel != "" || hasClipMap

		var imgBytes []byte
		var outW, outH int
		usedControlBridge := false

		// Capture native surface without touching viewport geometry first, then downscale the image.
		if !fullPage && !hasExplicitClip && s.ctrl != nil && s.ctrl.Available() {
			if cbBytes, cw, ch, cbErr := s.ctrl.CaptureScreenshot(ctx, tab.TargetID, format, quality, maxW, maxH, optSpeed); cbErr == nil && len(cbBytes) > 0 {
				imgBytes = cbBytes
				outW = cw
				outH = ch
				usedControlBridge = true
			}
		}

		// The captured area in viewport coordinates, to map them onto the image.
		areaX, areaY, areaW, areaH := 0.0, 0.0, vpW, vpH

		if !usedControlBridge && s.browser != nil {
			cdpParams := map[string]any{
				"format":           format,
				"optimizeForSpeed": optSpeed,
			}
			if format == "jpeg" || format == "webp" {
				cdpParams["quality"] = quality
			}
			// layout returns the page's size and how far it is scrolled.
			layout := func() (w, h, scrollX, scrollY float64, err error) {
				var lm struct {
					Content struct {
						Width  float64 `json:"width"`
						Height float64 `json:"height"`
					} `json:"cssContentSize"`
					Viewport struct {
						PageX float64 `json:"pageX"`
						PageY float64 `json:"pageY"`
					} `json:"cssLayoutViewport"`
				}
				err = s.sendFrame(ctx, tab.SessionID, "Page.getLayoutMetrics", nil, &lm)
				return lm.Content.Width, lm.Content.Height, lm.Viewport.PageX, lm.Viewport.PageY, err
			}
			var clip map[string]any // nil captures the viewport.
			clipScale := 1.0
			switch {
			case fullPage:
				cdpParams["captureBeyondViewport"] = true
				if w, h, sx, sy, err := layout(); err == nil && w > 0 && h > 0 {
					areaX, areaY, areaW, areaH = -sx, -sy, w, h
					clip = map[string]any{"x": 0, "y": 0, "width": w, "height": h}
				}
			case elRef != "" || sel != "":
				node, err := s.findElement(ctx, tab, elRef, sel)
				if err != nil {
					return ToolCallResult{}, err
				}
				if _, _, err := s.scrollIntoView(ctx, tab, node); err != nil {
					return ToolCallResult{}, err
				}
				s.awaitPaint(ctx, tab)
				box, err := s.nodeBox(ctx, tab, node)
				if err != nil {
					return ToolCallResult{}, err
				}
				box = box.within(vpW, vpH) // The rest is not drawn.
				areaX, areaY, areaW, areaH = box.X, box.Y, max(1.0, box.Width), max(1.0, box.Height)
				clip = map[string]any{"x": areaX, "y": areaY, "width": areaW, "height": areaH}
			case hasClipMap:
				cx, _ := argFloat(clipMap, "x")
				cy, _ := argFloat(clipMap, "y")
				cw, _ := argFloat(clipMap, "width")
				ch, _ := argFloat(clipMap, "height")
				if scale, ok := argFloat(clipMap, "scale"); ok && scale > 0 {
					clipScale = scale
				}
				unit := argStr(clipMap, "coord_unit")
				if strings.EqualFold(unit, "percent") || unit == "%" || strings.EqualFold(unit, "pct") {
					cx = (cx / 100.0) * vpW
					cy = (cy / 100.0) * vpH
					cw = (cw / 100.0) * vpW
					ch = (ch / 100.0) * vpH
				}
				areaX, areaY, areaW, areaH = cx, cy, cw, ch
				clip = map[string]any{"x": cx, "y": cy, "width": cw, "height": ch}
			}

			if clip != nil && !fullPage { // Chromium counts from the top of the document.
				if _, _, sx, sy, err := layout(); err == nil {
					clip["x"], clip["y"] = areaX+sx, areaY+sy
				}
			}

			capture := func(scale float64) error {
				if clip != nil {
					clip["scale"] = clipScale * scale
					cdpParams["clip"] = clip
				}
				raw, err := s.browser.Send(ctx, tab.SessionID, "Page.captureScreenshot", cdpParams)
				if err != nil {
					return fmt.Errorf("Page.captureScreenshot: %w", err)
				}
				var res struct {
					Data string `json:"data"`
				}
				if err := json.Unmarshal(raw, &res); err != nil || res.Data == "" {
					return errors.New("empty screenshot data")
				}
				imgBytes, err = base64.StdEncoding.DecodeString(res.Data)
				return err
			}
			if err := capture(1); err != nil {
				return ToolCallResult{}, err
			}
			// Chromium scales while it captures, which works for every format. If its rounding goes
			// past a limit, it captures once more, a little smaller.
			if w, h, err := media.ImageDimensions(imgBytes); err == nil && w > 0 && h > 0 {
				fit := func(w, h int, margin float64) float64 {
					f := 1.0
					if maxW > 0 && w > maxW {
						f = min(f, (float64(maxW)-margin)/float64(w))
					}
					if maxH > 0 && h > maxH {
						f = min(f, (float64(maxH)-margin)/float64(h))
					}
					return f
				}
				if scale := fit(w, h, 0); scale < 1 {
					if clip == nil {
						if _, _, sx, sy, err := layout(); err == nil {
							clip = map[string]any{"x": sx, "y": sy, "width": vpW, "height": vpH}
						}
					}
					if clip != nil {
						if err := capture(scale); err != nil {
							return ToolCallResult{}, err
						}
						if w2, h2, err := media.ImageDimensions(imgBytes); err == nil && fit(w2, h2, 0) < 1 {
							if err := capture(scale * fit(w2, h2, 0.5)); err != nil {
								return ToolCallResult{}, err
							}
						}
					}
				}
			}
			imgBytes, outW, outH, _ = media.DownscaleImageIfNeeded(imgBytes, format, maxW, maxH, quality)
		}

		meta := map[string]any{
			"tab_id":            tab.ID,
			"format":            format,
			"bytes":             len(imgBytes),
			"viewport":          map[string]any{"width": vpW, "height": vpH},
			"output_resolution": map[string]any{"width": outW, "height": outH},
			"origin":            map[string]any{"x": areaX, "y": areaY},
			"scale_x":           float64(outW) / max(1.0, areaW),
			"scale_y":           float64(outH) / max(1.0, areaH),
		}

		retMode := strings.ToLower(strings.TrimSpace(argStr(args, "return_mode")))
		if retMode == "" {
			retMode = "inline"
		}
		if retMode == "file" || retMode == "both" {
			f, err := os.CreateTemp("", "argentum-shot-*."+format)
			if err == nil {
				_, _ = f.Write(imgBytes)
				_ = f.Close()
				meta["file_path"] = f.Name()
			}
		}

		metaJSON, _ := json.Marshal(meta)
		blocks := []ContentBlock{{Type: "text", Text: string(metaJSON)}}
		if retMode != "file" {
			blocks = append(blocks, ContentBlock{
				Type:     "image",
				Data:     base64.StdEncoding.EncodeToString(imgBytes),
				MimeType: "image/" + format,
			})
		}
		return ToolCallResult{Content: blocks, StructuredContent: meta}, nil
	})
}

func (s *Server) registerInputTools() {
	s.addTool("key_down", "Press a key and keep it held until key_up or keys_release_all.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "key": map[string]any{"type": "string"}, "modifiers": map[string]any{"type": "array"}, "repeat_ms": map[string]any{"type": "integer"}},
		"required":   []string{"key"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		repMs, ok := argInt(args, "repeat_ms")
		if !ok {
			repMs = input.KeyboardRepeat
		}
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.KeyDown(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, argStr(args, "key"), argStrSlice(args, "modifiers"), repMs)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "held_keys": s.input.HeldKeys(tab.ID)}), nil
	})

	s.addTool("key_up", "Release a held key.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "key": map[string]any{"type": "string"}},
		"required":   []string{"key"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.KeyUp(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, argStr(args, "key"))
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "held_keys": s.input.HeldKeys(tab.ID)}), nil
	})

	s.addTool("key_press", "Press and release a key. To type text, send one key_press step per character with input_sequence.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "key": map[string]any{"type": "string"}, "modifiers": map[string]any{"type": "array"}, "hold_ms": map[string]any{"type": "integer"}, "repeat_ms": map[string]any{"type": "integer"}},
		"required":   []string{"key"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		holdMs, _ := argInt(args, "hold_ms")
		repMs, _ := argInt(args, "repeat_ms")
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.KeyPress(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, argStr(args, "key"), argStrSlice(args, "modifiers"), holdMs, repMs)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "pressed": argStr(args, "key"), "hold_ms": holdMs}), nil
	})

	s.addTool("keys_release_all", "Release every held key and mouse button on a tab.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		var released []string
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			var rerr error
			released, rerr = s.input.ReleaseAllKeys(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID})
			return rerr
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "released": released}), nil
	})

	s.addTool("mouse_move", "Move the pointer to an element or position. Scrolls the element into view first.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id": map[string]any{"type": "string"}, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"},
			"coord_unit": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"},
			"steps": map[string]any{"type": "integer"}, "duration_ms": map[string]any{"type": "integer"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		at, err := s.resolveTargetPoint(ctx, tab, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		steps, _ := argInt(args, "steps")
		dur, _ := argInt(args, "duration_ms")
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.MouseMove(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, at.X, at.Y, steps, dur)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"x": at.X, "y": at.Y}), nil
	})

	s.addTool("mouse_down", "Press a mouse button and keep it held until mouse_up.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "button": map[string]any{"type": "string"}, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"}, "coord_unit": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		_, hasX := argFloat(args, "x")
		_, hasY := argFloat(args, "y")
		hasXY := hasX && hasY || argStr(args, "ref") != "" || argStr(args, "selector") != ""
		var x, y float64
		if hasXY {
			at, err := s.resolveTargetPoint(ctx, tab, args)
			if err != nil {
				return ToolCallResult{}, err
			}
			x, y = at.X, at.Y
		}
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.MouseDown(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, argStr(args, "button"), hasXY, x, y, 1)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"ok": true}), nil
	})

	s.addTool("mouse_up", "Release a mouse button.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "button": map[string]any{"type": "string"}, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"}, "coord_unit": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		_, hasX := argFloat(args, "x")
		_, hasY := argFloat(args, "y")
		hasXY := hasX && hasY || argStr(args, "ref") != "" || argStr(args, "selector") != ""
		var x, y float64
		if hasXY {
			at, err := s.resolveTargetPoint(ctx, tab, args)
			if err != nil {
				return ToolCallResult{}, err
			}
			x, y = at.X, at.Y
		}
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.MouseUp(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, argStr(args, "button"), hasXY, x, y, 1)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"ok": true}), nil
	})

	s.addTool("mouse_click", "Click the center of an element, or a position. Scrolls the element into view and waits until it stops moving. Fails if it is not visible. If another element is in front of it, the click goes there, and covered_by names that element.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id": map[string]any{"type": "string"}, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"},
			"coord_unit": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"},
			"button": map[string]any{"type": "string"}, "click_count": map[string]any{"type": "integer"}, "hold_ms": map[string]any{"type": "integer"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		at, err := s.resolveTargetPoint(ctx, tab, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		front := s.coveredBy(ctx, at)
		cc, _ := argInt(args, "click_count")
		hm, _ := argInt(args, "hold_ms")
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.MouseClick(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, at.X, at.Y, argStr(args, "button"), cc, hm)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		out := map[string]any{"clicked": map[string]any{"x": at.X, "y": at.Y}}
		if front != "" {
			out["covered_by"] = front
		}
		return jsonResult(out), nil
	})

	s.addTool("mouse_wheel", "Scroll with the mouse wheel, and wait until the scrolling ends.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id": map[string]any{"type": "string"}, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"},
			"coord_unit": map[string]any{"type": "string"}, "delta_x": map[string]any{"type": "number"}, "delta_y": map[string]any{"type": "number"}, "steps": map[string]any{"type": "integer"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		x, y := 100.0, 100.0
		if _, ok := argFloat(args, "x"); ok {
			at, err := s.resolveTargetPoint(ctx, tab, args)
			if err != nil {
				return ToolCallResult{}, err
			}
			x, y = at.X, at.Y
		}
		dx, _ := argFloat(args, "delta_x")
		dy, _ := argFloat(args, "delta_y")
		steps, _ := argInt(args, "steps")
		var under nodeRef
		if s.browser != nil {
			under, _ = s.nodeAt(ctx, tab, x, y)
		}
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.MouseWheel(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, x, y, dx, dy, steps)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		if under.backendID != 0 && !s.dialogOpen(tab.ID) {
			s.waitScrollEnd(ctx, tab, under)
		}
		return jsonResult(map[string]any{"ok": true}), nil
	})

	s.addTool("drag_and_drop", "Drag from one element or position to another, or drop local files on the page. Scrolls the elements into view first; both must fit in the viewport together.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id":           map[string]any{"type": "string"},
			"start_x":          map[string]any{"type": "number"},
			"start_y":          map[string]any{"type": "number"},
			"end_x":            map[string]any{"type": "number"},
			"end_y":            map[string]any{"type": "number"},
			"start_ref":        map[string]any{"type": "string"},
			"end_ref":          map[string]any{"type": "string"},
			"coord_unit":       map[string]any{"type": "string"},
			"mode":             map[string]any{"type": "string"},
			"speed":            map[string]any{"type": []string{"string", "number"}},
			"speed_px_per_sec": map[string]any{"type": "number"},
			"step_delay_ms":    map[string]any{"type": "integer"},
			"steps":            map[string]any{"type": "integer"},
			"duration_ms":      map[string]any{"type": "integer"},
			"files":            map[string]any{"type": "array"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		unit := argStr(args, "coord_unit")
		var vpW, vpH float64
		if strings.EqualFold(unit, "percent") || unit == "%" || strings.EqualFold(unit, "pct") {
			vpW, vpH = s.tabViewport(ctx, tab)
		}
		var sx, sy, ex, ey float64
		sref, eref := argStr(args, "start_ref"), argStr(args, "end_ref")
		if eref != "" { // Before the start, so that the start is in view when the drag begins.
			if _, err := s.resolveTargetPoint(ctx, tab, map[string]any{"ref": eref}); err != nil {
				return ToolCallResult{}, err
			}
		}
		if sref != "" {
			at, err := s.resolveTargetPoint(ctx, tab, map[string]any{"ref": sref})
			if err != nil {
				return ToolCallResult{}, err
			}
			sx, sy = at.X, at.Y
		} else {
			rawSX, _ := argFloat(args, "start_x")
			rawSY, _ := argFloat(args, "start_y")
			sx, sy, err = input.ResolveCoords(rawSX, rawSY, unit, vpW, vpH)
			if err != nil {
				return ToolCallResult{}, err
			}
		}
		if eref != "" {
			b, _, err := s.resolveElementBox(ctx, tab, eref, "")
			if err != nil {
				return ToolCallResult{}, err
			}
			ex, ey = b.CenterX, b.CenterY
		} else {
			rawEX, _ := argFloat(args, "end_x")
			rawEY, _ := argFloat(args, "end_y")
			ex, ey, err = input.ResolveCoords(rawEX, rawEY, unit, vpW, vpH)
			if err != nil {
				return ToolCallResult{}, err
			}
		}

		files := argStrSlice(args, "files")
		if len(files) > 0 {
			files, err = events.ValidateUploadPaths(s.cfg.AllowUploadDirs, files)
			if err != nil {
				return ToolCallResult{}, err
			}
		}
		steps, _ := argInt(args, "steps")
		dur, _ := argInt(args, "duration_ms")
		stepDelayMs, _ := argInt(args, "step_delay_ms")
		speedPx, _ := argFloat(args, "speed_px_per_sec")
		var speedName string
		if rawSpeed, ok := args["speed"]; ok && rawSpeed != nil {
			sp, inst, serr := input.ParseDragSpeed(rawSpeed)
			if serr != nil {
				return ToolCallResult{}, serr
			}
			if inst {
				speedName = "instant"
			} else if speedPx == 0 && sp > 0 {
				speedPx = sp
			}
		}
		dragOpts := input.DragOptions{
			StartX: sx, StartY: sy, EndX: ex, EndY: ey,
			Mode: argStr(args, "mode"), Steps: steps, DurationMs: dur,
			Speed: speedName, SpeedPxPerSec: speedPx, StepDelayMs: stepDelayMs, Files: files,
		}
		dist := math.Hypot(ex-sx, ey-sy)
		resSteps, resDur, _, err := input.ResolveDragTiming(dist, dragOpts)
		if err != nil {
			return ToolCallResult{}, err
		}
		var usedMode string
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			var derr error
			usedMode, derr = s.input.DragAndDrop(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, dragOpts)
			return derr
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		effSpeed := 0.0
		if resDur > 0 {
			effSpeed = math.Round((dist*1000.0/float64(resDur))*10) / 10
		}
		return jsonResult(map[string]any{
			"tab_id":           tab.ID,
			"mode":             usedMode,
			"distance_px":      math.Round(dist*10) / 10,
			"steps":            resSteps,
			"duration_ms":      resDur,
			"speed_px_per_sec": effSpeed,
		}), nil
	})

	// input-advanced group
	s.addTool("input_sequence", "Run several keyboard and mouse steps in one call, with exact timing if needed. Also the way to type text: one key_press step per character.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "steps": map[string]any{"type": "array"}},
		"required":   []string{"steps"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		rawSteps, err := json.Marshal(args["steps"])
		if err != nil {
			return ToolCallResult{}, err
		}
		var steps []input.SequenceStep
		if err := json.Unmarshal(rawSteps, &steps); err != nil {
			return ToolCallResult{}, err
		}
		for i := range steps {
			if len(steps[i].Files) > 0 {
				validated, err := events.ValidateUploadPaths(s.cfg.AllowUploadDirs, steps[i].Files)
				if err != nil {
					return ToolCallResult{}, err
				}
				steps[i].Files = validated
			}
		}
		vpW, vpH := s.tabViewport(ctx, tab)
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.ExecuteSequence(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, steps, vpW, vpH)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "executed_steps": len(steps), "held_keys": s.input.HeldKeys(tab.ID)}), nil
	})

	s.addTool("mouse_move_relative", "Move the mouse by a distance while the page or an iframe has locked the pointer, as in 3D games. Fails if none has.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "dx": map[string]any{"type": "number"}, "dy": map[string]any{"type": "number"}, "steps": map[string]any{"type": "integer"}, "duration_ms": map[string]any{"type": "integer"}},
		"required":   []string{"dx", "dy"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		dx, _ := argFloat(args, "dx")
		dy, _ := argFloat(args, "dy")
		steps, _ := argInt(args, "steps")
		dur, _ := argInt(args, "duration_ms")
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.MouseMoveRelative(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, dx, dy, steps, dur)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"dx": dx, "dy": dy}), nil
	})

	s.addTool("touch_tap", "Tap an element or a position with one finger. Scrolls and checks the element as mouse_click does.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "x": map[string]any{"type": "number"}, "y": map[string]any{"type": "number"}, "coord_unit": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		at, err := s.resolveTargetPoint(ctx, tab, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		front := s.coveredBy(ctx, at)
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.TouchTap(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, at.X, at.Y)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		out := map[string]any{"x": at.X, "y": at.Y}
		if front != "" {
			out["covered_by"] = front
		}
		return jsonResult(out), nil
	})

	s.addTool("touch_swipe", "Swipe with one finger.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "start_x": map[string]any{"type": "number"}, "start_y": map[string]any{"type": "number"}, "end_x": map[string]any{"type": "number"}, "end_y": map[string]any{"type": "number"}, "coord_unit": map[string]any{"type": "string"}, "steps": map[string]any{"type": "integer"}, "duration_ms": map[string]any{"type": "integer"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		unit := argStr(args, "coord_unit")
		var vpW, vpH float64
		if strings.EqualFold(unit, "percent") || unit == "%" || strings.EqualFold(unit, "pct") {
			vpW, vpH = s.tabViewport(ctx, tab)
		}
		sx0, _ := argFloat(args, "start_x")
		sy0, _ := argFloat(args, "start_y")
		ex0, _ := argFloat(args, "end_x")
		ey0, _ := argFloat(args, "end_y")
		sx, sy, err := input.ResolveCoords(sx0, sy0, unit, vpW, vpH)
		if err != nil {
			return ToolCallResult{}, err
		}
		ex, ey, err := input.ResolveCoords(ex0, ey0, unit, vpW, vpH)
		if err != nil {
			return ToolCallResult{}, err
		}
		steps, _ := argInt(args, "steps")
		dur, _ := argInt(args, "duration_ms")
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.TouchSwipe(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, sx, sy, ex, ey, steps, dur)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"ok": true}), nil
	})

	s.addTool("touch_pinch", "Pinch with two fingers.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "cx": map[string]any{"type": "number"}, "cy": map[string]any{"type": "number"}, "start_dist": map[string]any{"type": "number"}, "end_dist": map[string]any{"type": "number"}, "steps": map[string]any{"type": "integer"}, "duration_ms": map[string]any{"type": "integer"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		cx, _ := argFloat(args, "cx")
		cy, _ := argFloat(args, "cy")
		sd, _ := argFloat(args, "start_dist")
		ed, _ := argFloat(args, "end_dist")
		steps, _ := argInt(args, "steps")
		dur, _ := argInt(args, "duration_ms")
		err = s.sessions.WithTabLock(tab.ID, ms.AgentID, ms.IsAdmin, func(t *session.Tab) error {
			return s.input.TouchPinch(ctx, input.TabRef{TabID: t.ID, TargetID: t.TargetID, CDPSessionID: t.SessionID}, cx, cy, sd, ed, steps, dur)
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"ok": true}), nil
	})
}

func (s *Server) registerDialogAndTransferTools() {
	s.addTool("dialog_configure", "Set automatic policy for JS dialogs (pause_and_notify, auto_accept, auto_dismiss) in this agent's tabs. An admin sets the default for agents without their own.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"policy": map[string]any{"type": "string", "enum": []string{string(events.PolicyPauseAndNotify), string(events.PolicyAutoAccept), string(events.PolicyAutoDismiss)}}},
		"required":   []string{"policy"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		p := events.Policy(argStr(args, "policy"))
		switch p {
		case events.PolicyPauseAndNotify, events.PolicyAutoAccept, events.PolicyAutoDismiss:
		default:
			return ToolCallResult{}, fmt.Errorf("unsupported dialog policy %q (expected pause_and_notify, auto_accept, or auto_dismiss)", p)
		}
		if ms.IsAdmin {
			return jsonResult(s.events.SetPolicies(func(c *events.PolicyConfig) { c.Dialog = p })), nil
		}
		s.events.SetDialogPolicy(ms.AgentID, p)
		cfg := s.events.Policies()
		cfg.Dialog = p
		return jsonResult(cfg), nil
	})

	s.addTool("dialog_handle", "Accept or dismiss a pending JavaScript dialog (alert/confirm/prompt/beforeunload).", map[string]any{
		"type":       "object",
		"properties": map[string]any{"dialog_id": map[string]any{"type": "string"}, "tab_id": map[string]any{"type": "string"}, "accept": map[string]any{"type": "boolean"}, "prompt_text": map[string]any{"type": "string"}},
		"required":   []string{"accept"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		did := argStr(args, "dialog_id")
		tid := argStr(args, "tab_id")
		var ev events.Event
		var ok bool
		if did != "" {
			ev, ok = s.events.PendingByID(did)
			ok = ok && ev.Kind == events.KindDialogOpened
		} else {
			agent := ms.AgentID
			if ms.IsAdmin {
				agent = "*"
			}
			ev, ok = s.events.LatestPending(agent, tid, events.KindDialogOpened)
		}
		if !ok {
			return ToolCallResult{}, errors.New("no matching pending JavaScript dialog")
		}
		tab, err := s.sessions.GetTabForAgent(ev.TabID, ms.AgentID, ms.IsAdmin)
		if err != nil {
			return ToolCallResult{}, err
		}
		if ev, ok = s.events.Resolve(ev.ID); !ok {
			return ToolCallResult{}, errors.New("the JavaScript dialog was already handled")
		}
		accept, _ := argBool(args, "accept")
		params := map[string]any{"accept": accept}
		if pt := argStr(args, "prompt_text"); pt != "" {
			params["promptText"] = pt
		}
		if s.browser != nil {
			if _, err := s.browser.Send(ctx, tab.SessionID, "Page.handleJavaScriptDialog", params); err != nil {
				return ToolCallResult{}, err
			}
		}
		return jsonResult(map[string]any{"handled": ev.ID, "accept": accept}), nil
	})

	s.addTool("file_chooser_respond", "Respond to an intercepted file chooser with host paths, or cancel. Also answers showOpenFilePicker, showSaveFilePicker (the path to write) and showDirectoryPicker.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"chooser_id": map[string]any{"type": "string"}, "tab_id": map[string]any{"type": "string"}, "paths": map[string]any{"type": "array"}, "cancel": map[string]any{"type": "boolean"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		cid := argStr(args, "chooser_id")
		if cid == "" {
			agent := ms.AgentID
			if ms.IsAdmin {
				agent = "*"
			}
			if latest, found := s.events.LatestPending(agent, argStr(args, "tab_id"), events.KindFileChooserOpened); found {
				cid = latest.ID
			}
		}
		s.mu.Lock()
		ch := s.choosers[cid]
		s.mu.Unlock()
		if ch == nil {
			return ToolCallResult{}, errors.New("no matching pending file chooser")
		}
		if _, err := s.sessions.GetTabForAgent(ch.TabID, ms.AgentID, ms.IsAdmin); err != nil {
			return ToolCallResult{}, err
		}

		cancel, _ := argBool(args, "cancel")
		if cancel {
			if ch.PickerID != "" {
				if _, err := s.ctrl.Call(ctx, "filePicker.respond", map[string]any{"pickerId": ch.PickerID}); err != nil {
					return ToolCallResult{}, err
				}
			}
			s.dropPrompt(cid)
			return jsonResult(map[string]any{"chooser_id": cid, "canceled": true}), nil
		}
		validate := events.ValidateUploadPaths
		if ch.Mode == "save" {
			validate = events.ValidateSavePaths
		}
		paths, err := validate(s.cfg.AllowUploadDirs, argStrSlice(args, "paths"))
		if err != nil {
			return ToolCallResult{}, err
		}
		if err := checkChooserPaths(ch.Mode, paths); err != nil {
			return ToolCallResult{}, err
		}
		if ch.PickerID != "" {
			if _, err := s.ctrl.Call(ctx, "filePicker.respond", map[string]any{"pickerId": ch.PickerID, "paths": paths}); err != nil {
				return ToolCallResult{}, err
			}
		} else if s.browser != nil {
			if _, err := s.browser.Send(ctx, ch.CDPSessionID, "DOM.setFileInputFiles", map[string]any{
				"files":         paths,
				"backendNodeId": ch.BackendNodeID,
			}); err != nil {
				return ToolCallResult{}, err
			}
		}
		s.dropPrompt(cid)
		return jsonResult(map[string]any{"chooser_id": cid, "files": paths}), nil
	})

	s.addTool("element_upload_files", "Directly set files on a <input type=file> via ref or CSS selector.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "ref": map[string]any{"type": "string"}, "selector": map[string]any{"type": "string"}, "paths": map[string]any{"type": "array"}},
		"required":   []string{"paths"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		paths, err := events.ValidateUploadPaths(s.cfg.AllowUploadDirs, argStrSlice(args, "paths"))
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser == nil {
			return jsonResult(map[string]any{"files": paths}), nil
		}
		var node nodeRef
		if ref := argStr(args, "ref"); ref != "" {
			var ok bool
			if node, ok = s.refNode(tab, ref); !ok {
				return ToolCallResult{}, fmt.Errorf("unknown element ref %q (call page_snapshot first)", ref)
			}
		} else if sel := argStr(args, "selector"); sel != "" {
			if node, err = s.findNode(ctx, tab, sel); err != nil {
				return ToolCallResult{}, err
			}
		} else {
			return ToolCallResult{}, errors.New("ref or selector is required")
		}
		if _, err := s.browser.Send(ctx, node.session, "DOM.setFileInputFiles", map[string]any{"files": paths, "backendNodeId": node.backendID}); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "files": paths}), nil
	})

	s.addTool("download_configure", "Set how this agent's downloads are saved: allow (with the suggested file name), allowAndName (with the download ID as the name; used if mode is omitted), deny, or default (the server's settings). dir is the target directory. An admin sets the default for agents without their own settings.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"mode": map[string]any{"type": "string", "enum": []string{"allow", "allowAndName", "deny", "default"}}, "dir": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		agent := ms.AgentID
		if ms.IsAdmin {
			agent = ""
		}
		settings, err := s.configureDownloads(agent, argStr(args, "mode"), argStr(args, "dir"))
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(settings), nil
	})

	s.addTool("download_list", "List your downloads, with their state and where they were saved.", map[string]any{
		"type": "object", "properties": map[string]any{},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		agent := ms.AgentID
		if ms.IsAdmin {
			agent = "*"
		}
		return jsonResult(map[string]any{"downloads": s.events.ListDownloads(agent)}), nil
	})

	s.addTool("download_action", "Cancel an unfinished download, or move or rename a completed one.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"download_id": map[string]any{"type": "string"}, "action": map[string]any{"type": "string"}, "save_as_filename": map[string]any{"type": "string"}},
		"required":   []string{"download_id", "action"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		did := argStr(args, "download_id")
		rec, ok := s.events.GetDownload(did)
		if !ok {
			return ToolCallResult{}, fmt.Errorf("download %q not found", did)
		}
		if !ms.IsAdmin && rec.AgentID != "" && rec.AgentID != ms.AgentID {
			return ToolCallResult{}, session.ErrAccessDenied
		}
		action := strings.ToLower(strings.TrimSpace(argStr(args, "action")))
		switch action {
		case "cancel":
			if rec.State == "completed" {
				return ToolCallResult{}, fmt.Errorf("download %q is already completed", did)
			}
			if err := s.cancelDownload(ctx, rec); err != nil {
				return ToolCallResult{}, err
			}
			rec.State = "canceled"
			rec = s.events.UpsertDownload(rec)
		case "accept", "save_as":
			if saveAs := argStr(args, "save_as_filename"); saveAs != "" {
				if rec.State != "completed" {
					return ToolCallResult{}, fmt.Errorf("download %q is not completed (%s)", did, rec.State)
				}
				dst := saveAs
				if dir := s.events.DownloadSettings(rec.AgentID).Dir; !filepath.IsAbs(dst) && dir != "" {
					dst = filepath.Join(dir, filepath.Base(saveAs))
				}
				if dst != rec.SavePath {
					if err := moveFile(rec.SavePath, dst); err != nil {
						return ToolCallResult{}, err
					}
					rec.SavePath = dst
					rec = s.events.UpsertDownload(rec)
				}
			}
		default:
			return ToolCallResult{}, fmt.Errorf("unsupported download_action %q", action)
		}
		return jsonResult(rec), nil
	})

	s.addTool("permission_respond", "Set a browser permission such as geolocation for the sites you visit, before they ask or after, or answer a pending file access request.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"permission_id": map[string]any{"type": "string"}, "origin": map[string]any{"type": "string"}, "permission": map[string]any{"type": "string"}, "setting": map[string]any{"type": "string"}},
		"required":   []string{"setting"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		if id := argStr(args, "permission_id"); id != "" || argStr(args, "permission") == "file-system" {
			if err := s.respondPermission(ctx, ms, id, argStr(args, "setting")); err != nil {
				return ToolCallResult{}, err
			}
			return jsonResult(map[string]any{"ok": true}), nil
		}
		if argStr(args, "permission") == "" {
			return ToolCallResult{}, errors.New("permission or permission_id is required")
		}
		if s.browser != nil {
			params := map[string]any{
				"permission": map[string]any{"name": argStr(args, "permission")},
				"setting":    argStr(args, "setting"), // granted | denied | prompt
			}
			if org := argStr(args, "origin"); org != "" {
				params["origin"] = org
			}
			ac, _, err := s.sessions.EnsureSession(ctx, ms.AgentID, ms.SessionKey, "")
			if err != nil {
				return ToolCallResult{}, err
			}
			if ac.BrowserContextID != "" { // Otherwise the main profile, which belongs to another agent.
				params["browserContextId"] = ac.BrowserContextID
			}
			if _, err := s.browser.Send(ctx, "", "Browser.setPermission", params); err != nil {
				return ToolCallResult{}, err
			}
		}
		return jsonResult(map[string]any{"ok": true}), nil
	})

	s.addTool("auth_respond", "Answer a pending HTTP Basic/Digest or proxy login prompt with username and password, or with action=CancelAuth. The page then reloads; wrong credentials raise a new prompt.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"auth_id": map[string]any{"type": "string"}, "action": map[string]any{"type": "string"}, "username": map[string]any{"type": "string"}, "password": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		aid := argStr(args, "auth_id")
		if aid == "" {
			agent := ms.AgentID
			if ms.IsAdmin {
				agent = "*"
			}
			if latest, ok := s.events.LatestPending(agent, "", events.KindAuthRequired); ok {
				aid = latest.ID
			}
		}
		s.mu.Lock()
		pa := s.auths[aid]
		s.mu.Unlock()
		if pa == nil {
			return ToolCallResult{}, errors.New("no matching pending auth challenge")
		}
		if _, err := s.sessions.GetTabForAgent(pa.TabID, ms.AgentID, ms.IsAdmin); err != nil {
			return ToolCallResult{}, err
		}

		action := argStr(args, "action")
		if action == "" {
			action = "ProvideCredentials"
		}
		reply := map[string]any{"authId": pa.PromptID}
		switch action {
		case "ProvideCredentials":
			reply["username"] = argStr(args, "username")
			reply["password"] = argStr(args, "password")
		case "CancelAuth":
			reply["cancel"] = true
		default:
			return ToolCallResult{}, fmt.Errorf("unknown action %q (expected ProvideCredentials or CancelAuth)", action)
		}
		if _, err := s.ctrl.Call(ctx, "auth.respond", reply); err != nil {
			return ToolCallResult{}, err
		}
		s.dropPrompt(aid)
		return jsonResult(map[string]any{"auth_id": aid, "action": action}), nil
	})
}

func (s *Server) registerMediaTools() {
	s.addTool("tab_set_muted", "Mute or unmute a tab's sound on the speakers. Audio capture still hears it.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "muted": map[string]any{"type": "boolean"}},
		"required":   []string{"muted"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		muted, _ := argBool(args, "muted")
		if s.ctrl != nil && s.ctrl.Available() {
			if err := s.ctrl.SetTabMuted(ctx, tab.TargetID, muted); err != nil {
				return ToolCallResult{}, err
			}
		} else {
			// Phase 1 best-effort page media element mute fallback until ControlBridge is built.
			_, _ = s.evalIsolated(ctx, tab, fmt.Sprintf(`document.querySelectorAll('audio,video').forEach(el => { el.muted = %v; })`, muted))
		}
		s.sessions.UpdateTabMeta(tab.ID, func(t *session.Tab) { t.Muted = muted })
		s.events.Publish(events.Event{
			Kind:       events.KindTabAudioChanged,
			AgentID:    tab.AgentID,
			SessionKey: tab.SessionKey,
			TabID:      tab.ID,
			Data:       map[string]any{"muted": muted, "audible": tab.Audible},
		})
		return jsonResult(map[string]any{"tab_id": tab.ID, "muted": muted}), nil
	})

	s.addTool("tab_audio_state", "Query a tab's mute and audibility state.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.ctrl != nil && s.ctrl.Available() {
			if st, err := s.ctrl.GetTabAudioState(ctx, tab.TargetID); err == nil {
				s.sessions.UpdateTabMeta(tab.ID, func(t *session.Tab) {
					t.Muted = st.Muted
					t.Audible = st.Audible
				})
				return jsonResult(map[string]any{"tab_id": tab.ID, "muted": st.Muted, "audible": st.Audible}), nil
			}
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "muted": tab.Muted, "audible": tab.Audible}), nil
	})

	s.addTool("tab_zoom", "Zoom a tab's page with CSS.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "zoom": map[string]any{"type": "number"}},
		"required":   []string{"zoom"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		z, _ := argFloat(args, "zoom")
		if z <= 0 {
			z = 1.0
		}
		_, _ = s.evalIsolated(ctx, tab, fmt.Sprintf(`document.documentElement.style.zoom = "%v"`, z))
		return jsonResult(map[string]any{"tab_id": tab.ID, "zoom": z}), nil
	})

	s.addTool("viewport_resize", "Change the size that a tab's page sees for its viewport. With a spoofed OS profile, the page keeps the profile's devicePixelRatio, touch points, pointer type, and user agent, whatever device_scale_factor and mobile say.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "width": map[string]any{"type": "integer"}, "height": map[string]any{"type": "integer"}, "device_scale_factor": map[string]any{"type": "number"}, "mobile": map[string]any{"type": "boolean"}},
		"required":   []string{"width", "height"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		w, _ := argInt(args, "width")
		h, _ := argInt(args, "height")
		dsf, okD := argFloat(args, "device_scale_factor")
		if !okD || dsf <= 0 {
			dsf = 1.0
		}
		mob, _ := argBool(args, "mobile")
		if s.browser != nil {
			if _, err := s.browser.Send(ctx, tab.SessionID, "Emulation.setDeviceMetricsOverride", map[string]any{
				"width": w, "height": h, "deviceScaleFactor": dsf, "mobile": mob,
			}); err != nil {
				return ToolCallResult{}, err
			}
		}
		rt := s.runtimeFor(tab.ID)
		rt.mu.Lock()
		rt.vpW = float64(w)
		rt.vpH = float64(h)
		rt.vpAt = time.Now()
		rt.mu.Unlock()
		return jsonResult(map[string]any{"tab_id": tab.ID, "width": w, "height": h}), nil
	})

	s.addTool("find_in_page", "Find text in the page and its iframes, also in text fields and their placeholders, but not in passwords. Returns up to 20 matches per frame with the text around them.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "query": map[string]any{"type": "string"}},
		"required":   []string{"query"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		qJSON, _ := json.Marshal(argStr(args, "query"))
		out := struct {
			Count   int      `json:"count"`
			Matches []string `json:"matches"`
		}{Matches: []string{}}
		err = s.evalStringInFrames(ctx, tab, fmt.Sprintf(`(() => {
			const q = %s;
			if (!q) return JSON.stringify({count: 0, matches: []});
			const texts = [(document.body && document.body.innerText) || ''];
			for (const el of document.querySelectorAll('input, textarea')) {
				if (!/^(password|hidden|checkbox|radio|file)$/.test(el.type) && el.checkVisibility()) texts.push(el.value || el.placeholder || '');
			}
			const matches = [];
			const ql = q.toLowerCase();
			for (const text of texts) {
				const lower = text.toLowerCase();
				let idx = 0;
				while ((idx = lower.indexOf(ql, idx)) !== -1 && matches.length < 20) {
					matches.push(text.slice(Math.max(0, idx-30), idx+q.length+30));
					idx += ql.length;
				}
			}
			return JSON.stringify({count: matches.length, matches});
		})()`, string(qJSON)), func(_ pageFrame, text []byte) bool {
			found := out
			found.Matches = nil
			if json.Unmarshal(text, &found) == nil {
				out.Count += found.Count
				out.Matches = append(out.Matches, found.Matches...)
			}
			return true
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(out), nil
	})

	s.addTool("pdf_export", "Save the page as a PDF file and return its path.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "output_path": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser == nil {
			return ToolCallResult{}, errors.New("browser unavailable")
		}
		raw, err := s.browser.Send(ctx, tab.SessionID, "Page.printToPDF", map[string]any{"printBackground": true})
		if err != nil {
			return ToolCallResult{}, err
		}
		var res struct {
			Data string `json:"data"`
		}
		if err := json.Unmarshal(raw, &res); err != nil || res.Data == "" {
			return ToolCallResult{}, errors.New("empty PDF data")
		}
		pdfBytes, err := base64.StdEncoding.DecodeString(res.Data)
		if err != nil {
			return ToolCallResult{}, err
		}
		outPath := argStr(args, "output_path")
		if outPath == "" {
			f, err := os.CreateTemp("", "argentum-page-*.pdf")
			if err != nil {
				return ToolCallResult{}, err
			}
			outPath = f.Name()
			_ = f.Close()
		}
		if err := os.WriteFile(outPath, pdfBytes, 0o644); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"tab_id": tab.ID, "file_path": outPath, "bytes": len(pdfBytes)}), nil
	})

	// media capability group
	s.addTool("media_status", "Count the active video and audio captures of all agents.", nil, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		v, a := s.media.Counts(ctx)
		return jsonResult(map[string]any{"video_capturers": v, "audio_capturers": a}), nil
	})

	s.addTool("stream_video_start", "Start a live video stream of a tab and return its URLs. They open in a video player or another browser, not in an Argentum tab. To look at a page yourself, use screenshot or stream_video_burst. Stop it with stream_video_stop.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id":       map[string]any{"type": "string"},
			"codec":        map[string]any{"type": "string"},
			"resolution":   map[string]any{"type": "string"},
			"max_width":    map[string]any{"type": "integer"},
			"max_height":   map[string]any{"type": "integer"},
			"fps":          map[string]any{"type": "integer"},
			"quality":      map[string]any{"type": "integer"},
			"bitrate_kbps": map[string]any{"type": "integer"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		vpW, vpH := s.tabViewport(ctx, tab)
		maxW, _ := argInt(args, "max_width")
		maxH, _ := argInt(args, "max_height")
		fps, _ := argInt(args, "fps")
		qual, _ := argInt(args, "quality")
		br, _ := argInt(args, "bitrate_kbps")
		st, err := s.media.StartVideo(ctx, media.StartVideoOptions{
			TabID:        tab.ID,
			TargetID:     tab.TargetID,
			CDPSessionID: tab.SessionID,
			AgentID:      ms.AgentID,
			Codec:        argStr(args, "codec"),
			Resolution:   argStr(args, "resolution"),
			MaxWidth:     maxW,
			MaxHeight:    maxH,
			FPS:          fps,
			Quality:      qual,
			BitrateKbps:  br,
			ViewportW:    int(vpW),
			ViewportH:    int(vpH),
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		base := s.cfg.BaseURL
		wsBase := strings.Replace(base, "http://", "ws://", 1)
		return jsonResult(map[string]any{
			"stream_id": st.ID,
			"tab_id":    tab.ID,
			"codec":     st.Codec,
			"webm_url":  fmt.Sprintf("%s/streams/video/%s.webm", base, tab.ID),
			"mjpeg_url": fmt.Sprintf("%s/streams/video/%s/mjpeg", base, tab.ID),
			"ws_url":    fmt.Sprintf("%s/streams/video/%s", wsBase, tab.ID),
			"viewport":  map[string]any{"width": int(vpW), "height": int(vpH)},
			"stream_resolution": map[string]any{
				"width":  st.MaxWidth,
				"height": st.MaxHeight,
			},
			"scale_x": float64(st.MaxWidth) / max(1.0, vpW),
			"scale_y": float64(st.MaxHeight) / max(1.0, vpH),
		}), nil
	})

	s.addTool("stream_video_configure", "Change the size, frame rate, or bitrate of a running video stream. Settings you leave out keep their values.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"stream_id": map[string]any{"type": "string"}, "resolution": map[string]any{"type": "string"}, "max_width": map[string]any{"type": "integer"}, "max_height": map[string]any{"type": "integer"}, "fps": map[string]any{"type": "integer"}, "bitrate_kbps": map[string]any{"type": "integer"}},
		"required":   []string{"stream_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		mw, _ := argInt(args, "max_width")
		mh, _ := argInt(args, "max_height")
		fps, _ := argInt(args, "fps")
		br, _ := argInt(args, "bitrate_kbps")
		sid := argStr(args, "stream_id")
		if err := s.checkStreamAccess(ms, sid); err != nil {
			return ToolCallResult{}, err
		}
		st, err := s.media.ConfigureVideo(ctx, sid, argStr(args, "resolution"), mw, mh, fps, br)
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{
			"stream_id":         st.ID,
			"stream_resolution": map[string]any{"width": st.MaxWidth, "height": st.MaxHeight},
			"fps":               st.FPS,
		}), nil
	})

	s.addTool("stream_video_stop", "Stop a video stream.", map[string]any{
		"type": "object", "properties": map[string]any{"stream_id": map[string]any{"type": "string"}, "tab_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		if sid := argStr(args, "stream_id"); sid != "" {
			if err := s.checkStreamAccess(ms, sid); err != nil {
				return ToolCallResult{}, err
			}
			return jsonResult(map[string]any{"stopped": s.media.StopVideo(sid)}), nil
		}
		if tid := argStr(args, "tab_id"); tid != "" {
			if _, err := s.sessions.GetTabForAgent(tid, ms.AgentID, ms.IsAdmin); err != nil {
				return ToolCallResult{}, err
			}
			s.media.StopVideoForTab(tid)
			return jsonResult(map[string]any{"stopped": true}), nil
		}
		return ToolCallResult{}, errors.New("stream_id or tab_id is required")
	})

	s.addTool("stream_video_burst", "Capture several frames in a row and return them as images, to see motion.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "count": map[string]any{"type": "integer"}, "interval_ms": map[string]any{"type": "integer"}, "format": map[string]any{"type": "string"}, "resolution": map[string]any{"type": "string"}, "max_width": map[string]any{"type": "integer"}, "max_height": map[string]any{"type": "integer"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		count, _ := argInt(args, "count")
		if count <= 0 {
			count = 4
		}
		intervalMs, _ := argInt(args, "interval_ms")
		if intervalMs <= 0 {
			intervalMs = 80
		}
		format := strings.ToLower(strings.TrimSpace(argStr(args, "format")))
		if format == "" {
			format = "webp"
		}
		maxW, _ := argInt(args, "max_width")
		maxH, _ := argInt(args, "max_height")
		resolution := argStr(args, "resolution")
		vpW, vpH := s.tabViewport(ctx, tab)
		if resolution != "" || maxW > 0 || maxH > 0 {
			rw, rh, rerr := media.ResolutionDims(resolution, maxW, maxH, int(vpW), int(vpH))
			if rerr != nil {
				return ToolCallResult{}, rerr
			}
			maxW, maxH = rw, rh
		}

		blocks := make([]ContentBlock, 0, count+1)
		var outW, outH int
		for i := 0; i < count; i++ {
			var b []byte
			usedCB := false
			if s.ctrl != nil && s.ctrl.Available() {
				if cbBytes, cw, ch, cbErr := s.ctrl.CaptureScreenshot(ctx, tab.TargetID, format, 75, maxW, maxH, true); cbErr == nil && len(cbBytes) > 0 {
					b = cbBytes
					outW = cw
					outH = ch
					usedCB = true
				}
			}
			if !usedCB && s.browser != nil {
				shotParams := map[string]any{
					"format":           format,
					"quality":          75,
					"optimizeForSpeed": true,
				}
				raw, err := s.browser.Send(ctx, tab.SessionID, "Page.captureScreenshot", shotParams)
				if err != nil {
					return ToolCallResult{}, err
				}
				var res struct {
					Data string `json:"data"`
				}
				_ = json.Unmarshal(raw, &res)
				b, _ = base64.StdEncoding.DecodeString(res.Data)
				b, outW, outH, _ = media.DownscaleImageIfNeeded(b, format, maxW, maxH, 75)
			}
			if len(b) > 0 {
				blocks = append(blocks, ContentBlock{
					Type:     "image",
					Data:     base64.StdEncoding.EncodeToString(b),
					MimeType: "image/" + format,
				})
			}
			if i+1 < count {
				select {
				case <-ctx.Done():
					return ToolCallResult{}, ctx.Err()
				case <-time.After(time.Duration(intervalMs) * time.Millisecond):
				}
			}
		}
		meta := map[string]any{
			"tab_id":            tab.ID,
			"count":             count,
			"format":            format,
			"viewport":          map[string]any{"width": vpW, "height": vpH},
			"output_resolution": map[string]any{"width": outW, "height": outH},
			"scale_x":           float64(outW) / max(1.0, vpW),
			"scale_y":           float64(outH) / max(1.0, vpH),
		}
		mb, _ := json.Marshal(meta)
		blocks = append([]ContentBlock{{Type: "text", Text: string(mb)}}, blocks...)
		return ToolCallResult{Content: blocks, StructuredContent: meta}, nil
	})

	s.addTool("stream_audio_start", "Start a live stream of a tab's sound and return its URLs, which open in a player or another browser, not in an Argentum tab. To listen yourself, use audio_capture_clip.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id":            map[string]any{"type": "string"},
			"format":            map[string]any{"type": "string"},
			"bitrate_kbps":      map[string]any{"type": "integer"},
			"sample_rate":       map[string]any{"type": "integer"},
			"channels":          map[string]any{"type": "integer"},
			"mute_local_output": map[string]any{"type": "boolean"},
		},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		br, _ := argInt(args, "bitrate_kbps")
		sr, _ := argInt(args, "sample_rate")
		ch, _ := argInt(args, "channels")
		muteLocal, _ := argBool(args, "mute_local_output")
		st, err := s.media.StartAudio(ctx, media.StartAudioOptions{
			TabID:           tab.ID,
			TargetID:        tab.TargetID,
			AgentID:         ms.AgentID,
			Format:          argStr(args, "format"),
			BitrateKbps:     br,
			SampleRate:      sr,
			Channels:        ch,
			MuteLocalOutput: muteLocal,
		})
		if err != nil {
			return ToolCallResult{}, err
		}
		base := s.cfg.BaseURL
		wsBase := strings.Replace(base, "http://", "ws://", 1)
		return jsonResult(map[string]any{
			"stream_id": st.ID,
			"tab_id":    tab.ID,
			"format":    st.Format,
			"http_url":  fmt.Sprintf("%s/streams/audio/%s.%s", base, tab.ID, st.Format),
			"ws_url":    fmt.Sprintf("%s/streams/audio/%s", wsBase, tab.ID),
		}), nil
	})

	s.addTool("stream_audio_stop", "Stop an audio stream.", map[string]any{
		"type": "object", "properties": map[string]any{"stream_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		sid := argStr(args, "stream_id")
		if err := s.checkStreamAccess(ms, sid); err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"stopped": s.media.StopAudio(sid)}), nil
	})

	s.addTool("audio_capture_clip", "Record a tab's sound for duration_ms and return it.", map[string]any{
		"type": "object",
		"properties": map[string]any{
			"tab_id":            map[string]any{"type": "string"},
			"duration_ms":       map[string]any{"type": "integer"},
			"format":            map[string]any{"type": "string"},
			"mute_local_output": map[string]any{"type": "boolean"},
		},
		"required": []string{"duration_ms"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		durMs, _ := argInt(args, "duration_ms")
		if durMs <= 0 {
			durMs = 500
		}
		format := strings.ToLower(strings.TrimSpace(argStr(args, "format")))
		if format == "" {
			format = "ogg"
		}
		muteLocal, _ := argBool(args, "mute_local_output")
		data, mimeType, rms, err := s.media.CaptureAudioClip(ctx, media.StartAudioOptions{
			TabID:           tab.ID,
			TargetID:        tab.TargetID,
			AgentID:         ms.AgentID,
			Format:          format,
			MuteLocalOutput: muteLocal,
		}, time.Duration(durMs)*time.Millisecond)
		if err != nil {
			return ToolCallResult{}, err
		}
		meta := map[string]any{
			"tab_id":      tab.ID,
			"duration_ms": durMs,
			"format":      format,
			"mime_type":   mimeType,
			"bytes":       len(data),
			"peak_rms":    rms,
		}
		mb, _ := json.Marshal(meta)
		return ToolCallResult{
			Content: []ContentBlock{
				{Type: "text", Text: string(mb)},
				{Type: "audio", Data: base64.StdEncoding.EncodeToString(data), MimeType: mimeType},
			},
			StructuredContent: meta,
		}, nil
	})
}

func (s *Server) registerOptionalCapTools() {
	// network
	s.addTool("network_requests", "List a tab's network requests. Recording starts with the first call, so call it before the action you want to observe.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "limit": map[string]any{"type": "integer"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		rt := s.runtimeFor(tab.ID)
		rt.mu.Lock()
		if !rt.networkOn && s.browser != nil {
			rt.networkOn = true
			rt.mu.Unlock()
			for _, id := range s.tabSessions(tab) {
				_ = s.sendFrame(ctx, id, "Network.enable", nil, nil)
			}
			rt.mu.Lock()
		}
		logs := append([]netRequestEntry{}, rt.netLogs...)
		rt.mu.Unlock()
		if limit, ok := argInt(args, "limit"); ok && limit > 0 && len(logs) > limit {
			logs = logs[len(logs)-limit:]
		}
		return jsonResult(map[string]any{"requests": logs}), nil
	})

	s.addTool("network_request_body", "Return the response body of a request from network_requests.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "request_id": map[string]any{"type": "string"}},
		"required":   []string{"request_id"},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser == nil {
			return jsonResult(map[string]any{"body": ""}), nil
		}
		requestID, sessionID := argStr(args, "request_id"), tab.SessionID
		rt := s.runtimeFor(tab.ID)
		rt.mu.Lock()
		for _, entry := range rt.netLogs {
			if entry.RequestID == requestID {
				sessionID = entry.session
			}
		}
		rt.mu.Unlock()
		raw, err := s.browser.Send(ctx, sessionID, "Network.getResponseBody", map[string]any{"requestId": requestID})
		if err != nil {
			return ToolCallResult{}, err
		}
		var out any
		_ = json.Unmarshal(raw, &out)
		return jsonResult(out), nil
	})

	s.addTool("network_conditions", "Simulate a slow connection or being offline in a tab.", map[string]any{
		"type":       "object",
		"properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "offline": map[string]any{"type": "boolean"}, "latency_ms": map[string]any{"type": "number"}, "download_bps": map[string]any{"type": "number"}, "upload_bps": map[string]any{"type": "number"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		offline, _ := argBool(args, "offline")
		lat, _ := argFloat(args, "latency_ms")
		dl, okDL := argFloat(args, "download_bps")
		if !okDL {
			dl = -1
		}
		ul, okUL := argFloat(args, "upload_bps")
		if !okUL {
			ul = -1
		}
		if s.browser != nil {
			conditions := map[string]any{"offline": offline, "latency": lat, "downloadThroughput": dl, "uploadThroughput": ul}
			rt := s.runtimeFor(tab.ID)
			rt.mu.Lock()
			rt.netConditions = conditions // For iframes that load later.
			rt.mu.Unlock()
			for _, id := range s.tabSessions(tab) {
				_ = s.sendFrame(ctx, id, "Network.enable", nil, nil)
				if err := s.sendFrame(ctx, id, "Network.emulateNetworkConditions", conditions, nil); err != nil && id == tab.SessionID {
					return ToolCallResult{}, err
				}
			}
		}
		return jsonResult(map[string]any{"offline": offline, "latency_ms": lat}), nil
	})

	// storage
	s.addTool("cookies_get", "Return all your cookies, for every site.", nil, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		st, err := s.sessions.ExportState(ctx, ms.AgentID)
		if err != nil {
			return ToolCallResult{}, err
		}
		var c any
		_ = json.Unmarshal(st.Cookies, &c)
		return jsonResult(map[string]any{"cookies": c}), nil
	})

	s.addTool("cookies_clear", "Delete all your cookies, for every site. Agents on the main profile delete the profile's.", nil, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		if s.browser != nil {
			params := map[string]any{}
			if tab.BrowserContextID != "" { // Chromium rejects an empty ID for the main profile.
				params["browserContextId"] = tab.BrowserContextID
			}
			if _, err := s.browser.Send(ctx, "", "Storage.clearCookies", params); err != nil {
				return ToolCallResult{}, err
			}
		}
		return jsonResult(map[string]any{"cleared": true}), nil
	})

	s.addTool("storage_get", "Return the localStorage or sessionStorage of the site open in a tab.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}, "kind": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		kind := "localStorage"
		if strings.EqualFold(argStr(args, "kind"), "session") || strings.EqualFold(argStr(args, "kind"), "sessionStorage") {
			kind = "sessionStorage"
		}
		raw, err := s.evalIsolated(ctx, tab, fmt.Sprintf(`JSON.stringify(Object.assign({}, %s))`, kind))
		if err != nil {
			return ToolCallResult{}, err
		}
		var sJSON string
		_ = json.Unmarshal(raw, &sJSON)
		var out any
		_ = json.Unmarshal([]byte(sJSON), &out)
		return jsonResult(map[string]any{"kind": kind, "entries": out}), nil
	})

	// devtools
	s.addTool("console_messages", "Read a tab's console messages, uncaught errors, and browser log. Capture starts with the first call, which also returns what Chromium still remembers of the current page.", map[string]any{
		"type": "object", "properties": map[string]any{"tab_id": map[string]any{"type": "string"}},
	}, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		tab, err := s.resolveTab(ctx, ms, args)
		if err != nil {
			return ToolCallResult{}, err
		}
		rt := s.runtimeFor(tab.ID)
		rt.mu.Lock()
		if !rt.consoleOn && s.browser != nil {
			rt.consoleOn = true
			rt.mu.Unlock()
			for _, id := range s.tabSessions(tab) {
				_ = s.sendFrame(ctx, id, "Log.enable", nil, nil)
				_ = s.sendFrame(ctx, id, "Runtime.enable", nil, nil)
			}
			rt.mu.Lock()
		}
		msgs := append([]consoleEntry{}, rt.consoleLogs...)
		rt.mu.Unlock()
		return jsonResult(map[string]any{"messages": msgs}), nil
	})

	s.addTool("performance_trace_start", "Start a Chromium performance trace of the whole browser.", nil, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		if s.browser == nil {
			return jsonResult(map[string]any{"started": true}), nil
		}
		rt := s.runtimeFor("browser")
		rt.mu.Lock()
		rt.tracingData = nil
		rt.tracingDone = make(chan struct{})
		rt.mu.Unlock()
		_, err := s.browser.Send(ctx, "", "Tracing.start", map[string]any{})
		if err != nil {
			return ToolCallResult{}, err
		}
		return jsonResult(map[string]any{"started": true}), nil
	})

	s.addTool("performance_trace_stop", "Stop the trace and return the number of events recorded.", nil, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		if s.browser == nil {
			return jsonResult(map[string]any{"events": 0}), nil
		}
		rt := s.runtimeFor("browser")
		rt.mu.Lock()
		done := rt.tracingDone
		rt.mu.Unlock()
		if _, err := s.browser.Send(ctx, "", "Tracing.end", nil); err != nil {
			return ToolCallResult{}, err
		}
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
		rt.mu.Lock()
		n := len(rt.tracingData)
		rt.mu.Unlock()
		return jsonResult(map[string]any{"events": n}), nil
	})

	// stealth
	s.addTool("argentum_stealth_status", "Tell whether the browser shows websites another computer (argentum_config_set), and whether the server can reach its control channel, which audio, login prompts, and file pickers need.", nil, func(ctx context.Context, ms *mcpSession, args map[string]any) (ToolCallResult, error) {
		return jsonResult(map[string]any{
			"control_bridge_available": s.ctrl != nil && s.ctrl.Available(),
			"argentum_config_set":      s.cfg.Spoofed,
		}), nil
	})
}
