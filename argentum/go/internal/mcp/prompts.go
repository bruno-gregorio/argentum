package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
)

// Login prompts and File System Access pickers live in the browser process, so ControlBridge
// reports them and answers them instead of CDP. Their event IDs are the ControlBridge prompt IDs.

// promptReplyTimeout bounds replies sent from an event handler, which has no caller to cancel them.
const promptReplyTimeout = 5 * time.Second

func (s *Server) handleAuthRequired(params json.RawMessage) {
	var p struct {
		AuthID   string `json:"auth_id"`
		TargetID string `json:"target_id"`
		Origin   string `json:"origin"`
		Realm    string `json:"realm"`
		Scheme   string `json:"scheme"`
		IsProxy  bool   `json:"is_proxy"`
	}
	if json.Unmarshal(params, &p) != nil || p.AuthID == "" {
		return
	}
	tab, ok := s.sessions.LookupByTarget(p.TargetID)
	if !ok {
		return // Not an agent's tab: the person using it answers the prompt.
	}
	dismiss := s.events.Policies().Auth == events.PolicyAutoDismiss
	if dismiss {
		s.replyAsync("auth.respond", map[string]any{"authId": p.AuthID, "cancel": true})
	} else {
		s.mu.Lock()
		s.auths[p.AuthID] = &pendingAuth{EventID: p.AuthID, TabID: tab.ID, PromptID: p.AuthID}
		s.mu.Unlock()
	}
	s.events.Publish(events.Event{
		ID:         p.AuthID,
		Kind:       events.KindAuthRequired,
		AgentID:    tab.AgentID,
		SessionKey: tab.SessionKey,
		TabID:      tab.ID,
		Pending:    !dismiss,
		Resolved:   dismiss,
		Data: map[string]any{
			"origin":   p.Origin,
			"realm":    p.Realm,
			"scheme":   p.Scheme,
			"is_proxy": p.IsProxy,
		},
	})
}

func (s *Server) handleFilePickerOpened(params json.RawMessage) {
	var p struct {
		PickerID      string `json:"picker_id"`
		TargetID      string `json:"target_id"`
		Mode          string `json:"mode"`
		SuggestedName string `json:"suggested_name"`
	}
	if json.Unmarshal(params, &p) != nil || p.PickerID == "" {
		return
	}
	tab, ok := s.sessions.LookupByTarget(p.TargetID)
	if !ok || s.events.Policies().FileChooser == events.PolicyAutoDismiss {
		s.replyAsync("filePicker.respond", map[string]any{"pickerId": p.PickerID})
		return
	}
	s.mu.Lock()
	s.choosers[p.PickerID] = &pendingChooser{
		EventID:      p.PickerID,
		TabID:        tab.ID,
		CDPSessionID: tab.SessionID,
		PickerID:     p.PickerID,
		Mode:         p.Mode,
	}
	s.mu.Unlock()
	data := map[string]any{"mode": p.Mode}
	if p.SuggestedName != "" {
		data["suggested_name"] = p.SuggestedName
	}
	s.events.Publish(events.Event{
		ID:         p.PickerID,
		Kind:       events.KindFileChooserOpened,
		AgentID:    tab.AgentID,
		SessionKey: tab.SessionKey,
		TabID:      tab.ID,
		Pending:    true,
		Data:       data,
	})
}

// handlePermissionRequested reports a page asking to read a folder or change a file it was given.
func (s *Server) handlePermissionRequested(params json.RawMessage) {
	var p struct {
		PermissionID string   `json:"permission_id"`
		TargetID     string   `json:"target_id"`
		Origin       string   `json:"origin"`
		Access       string   `json:"access"`
		Paths        []string `json:"paths"`
	}
	if json.Unmarshal(params, &p) != nil || p.PermissionID == "" {
		return
	}
	policy := s.events.Policies().Permission
	tab, ok := s.sessions.LookupByTarget(p.TargetID)
	pending := ok && policy != events.PolicyAutoAccept && policy != events.PolicyAutoDismiss
	if !pending {
		s.replyAsync("permission.respond", map[string]any{
			"permissionId": p.PermissionID, "granted": ok && policy == events.PolicyAutoAccept,
		})
	}
	if !ok {
		return
	}
	s.events.Publish(events.Event{
		ID:         p.PermissionID,
		Kind:       events.KindPermissionRequest,
		AgentID:    tab.AgentID,
		SessionKey: tab.SessionKey,
		TabID:      tab.ID,
		Pending:    pending,
		Resolved:   !pending,
		Data: map[string]any{
			"permission": "file-system",
			"origin":     p.Origin,
			"access":     p.Access,
			"paths":      p.Paths,
		},
	})
}

// respondPermission answers the file permission prompt id, or the agent's latest one.
func (s *Server) respondPermission(ctx context.Context, ms *mcpSession, id, setting string) error {
	if setting != "granted" && setting != "denied" {
		return fmt.Errorf("unknown setting %q (expected granted or denied)", setting)
	}
	agent := ms.AgentID
	if ms.IsAdmin {
		agent = "*"
	}
	if id == "" {
		ev, ok := s.events.LatestPending(agent, "", events.KindPermissionRequest)
		if !ok {
			return errors.New("no matching pending permission request")
		}
		id = ev.ID
	} else {
		owned := false
		for _, ev := range s.events.Pending(agent, "") {
			owned = owned || ev.ID == id && ev.Kind == events.KindPermissionRequest
		}
		if !owned {
			return errors.New("no matching pending permission request")
		}
	}
	if _, err := s.ctrl.Call(ctx, "permission.respond", map[string]any{"permissionId": id, "granted": setting == "granted"}); err != nil {
		return err
	}
	s.dropPrompt(id)
	return nil
}

// dropPrompt forgets a prompt the browser closed, e.g. because the page navigated away.
func (s *Server) dropPrompt(id string) {
	s.mu.Lock()
	delete(s.auths, id)
	delete(s.choosers, id)
	s.mu.Unlock()
	s.events.Resolve(id)
}

// replyAsync answers ControlBridge from its own event handler, which must not block.
func (s *Server) replyAsync(method string, params map[string]any) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), promptReplyTimeout)
		defer cancel()
		_, _ = s.ctrl.Call(ctx, method, params)
	}()
}

// waitPendingAuth returns the login prompt blocking tabID. The browser reports it just after the
// navigation that triggered it fails.
func (s *Server) waitPendingAuth(ctx context.Context, agentID, tabID string) (events.Event, bool) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		if ev, ok := s.events.LatestPending(agentID, tabID, events.KindAuthRequired); ok {
			return ev, true
		}
		if time.Now().After(deadline) {
			return events.Event{}, false
		}
		select {
		case <-ctx.Done():
			return events.Event{}, false
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// checkChooserPaths rejects paths the page could not have received from a real dialog.
func checkChooserPaths(mode string, paths []string) error {
	if len(paths) > 1 && mode != "selectMultiple" {
		return fmt.Errorf("this file chooser accepts one path, got %d", len(paths))
	}
	for _, p := range paths {
		info, err := os.Stat(p)
		if err != nil {
			if mode == "save" && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return err
		}
		// An <input webkitdirectory> reports selectMultiple, so only single modes are strict.
		if mode == "directory" && !info.IsDir() {
			return fmt.Errorf("%s is not a directory", p)
		}
		if (mode == "save" || mode == "selectSingle") && info.IsDir() {
			return fmt.Errorf("%s is a directory", p)
		}
	}
	return nil
}
