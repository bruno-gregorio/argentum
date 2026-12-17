package mcp

import (
	"context"
	"fmt"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// inputTools send input events. Their replies already return once a dialog opens.
var inputTools = map[string]bool{
	"mouse_move": true, "mouse_down": true, "mouse_up": true, "mouse_click": true, "mouse_wheel": true,
	"mouse_move_relative": true, "drag_and_drop": true, "input_sequence": true,
	"touch_tap": true, "touch_swipe": true, "touch_pinch": true,
	"key_down": true, "key_up": true, "key_press": true,
}

// pageTools need the page itself, which cannot run while one of its dialogs waits for an answer.
var pageTools = map[string]bool{
	"navigate": true, "go_back": true, "go_forward": true, "reload": true,
	"wait_for": true, "page_snapshot": true, "dom_mirror": true, "dom_query": true, "element_box": true,
	"eval_js": true, "find_in_page": true, "pdf_export": true, "element_upload_files": true,
	"storage_get": true, "viewport_resize": true, "tab_zoom": true,
}

// needsPage reports whether a call of tool needs the page to run.
func needsPage(tool string, args map[string]any) bool {
	if tool == "wait_for" && argStr(args, "selector") == "" && argStr(args, "text") == "" {
		return false // Only waits.
	}
	return pageTools[tool] || inputTools[tool]
}

// peekTab returns the tab a call would use, without creating one.
func (s *Server) peekTab(ms *mcpSession, args map[string]any) (*session.Tab, bool) {
	if id := argStr(args, "tab_id"); id != "" {
		tab, err := s.sessions.GetTabForAgent(id, ms.AgentID, ms.IsAdmin)
		return tab, err == nil
	}
	for _, key := range []string{ms.SessionKey, ""} {
		if tabs := s.sessions.ListTabs(ms.AgentID, key, ms.IsAdmin); len(tabs) > 0 {
			tab, err := s.sessions.GetTabForAgent(tabs[len(tabs)-1].ID, ms.AgentID, ms.IsAdmin)
			return tab, err == nil
		}
	}
	return nil, false
}

// dialogOpen reports whether a dialog of the tab waits for an answer.
func (s *Server) dialogOpen(tabID string) bool {
	select {
	case <-s.runtimeFor(tabID).waitsForDialog():
		return true
	default:
		return false
	}
}

// dialogBlocksError names the dialog that blocks a tab.
func (s *Server) dialogBlocksError(tab *session.Tab) error {
	if ev, ok := s.events.LatestPending("*", tab.ID, events.KindDialogOpened); ok {
		return fmt.Errorf("tab %s waits for an answer to its %v dialog %s (%q): answer it with dialog_handle first",
			tab.ID, ev.Data["type"], ev.ID, ev.Data["message"])
	}
	return fmt.Errorf("tab %s waits for an answer to a dialog: answer it with dialog_handle first", tab.ID)
}

// callTool runs a tool. Tools that need the page are refused while a dialog blocks it. If a dialog
// opens while one of them runs, the call returns at once instead of waiting for the answer.
func (s *Server) callTool(ctx context.Context, ms *mcpSession, name string, te toolEntry, args map[string]any) (ToolCallResult, error) {
	if s.browser == nil || !needsPage(name, args) {
		return te.Handler(ctx, ms, args)
	}
	tab, ok := s.peekTab(ms, args)
	if !ok {
		return te.Handler(ctx, ms, args)
	}
	if s.dialogOpen(tab.ID) {
		return ToolCallResult{}, s.dialogBlocksError(tab)
	}
	if inputTools[name] {
		return te.Handler(ctx, ms, args)
	}
	dialog := s.runtimeFor(tab.ID).waitsForDialog()
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		select {
		case <-dialog:
			cancel()
		case <-callCtx.Done():
		}
	}()
	res, err := te.Handler(callCtx, ms, args)
	if err != nil && ctx.Err() == nil && s.dialogOpen(tab.ID) {
		return jsonResult(map[string]any{"tab_id": tab.ID, "dialog_opened": true}), nil
	}
	return res, err
}
