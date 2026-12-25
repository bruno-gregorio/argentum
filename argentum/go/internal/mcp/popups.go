package mcp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// openedPage makes a page that one of the tabs opened, such as a link to a new tab or a popup, a tab of
// the same agent and task.
func (s *Server) openedPage(params json.RawMessage) {
	var p struct {
		TargetInfo struct {
			TargetID string `json:"targetId"`
			Type     string `json:"type"`
			OpenerID string `json:"openerId"`
			URL      string `json:"url"`
			Title    string `json:"title"`
		} `json:"targetInfo"`
	}
	info := &p.TargetInfo
	if json.Unmarshal(params, &p) != nil || info.Type != "page" || info.OpenerID == "" {
		return
	}
	opener, ok := s.tabOfFrame(info.OpenerID)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tab, err := s.sessions.AdoptTab(ctx, opener, info.TargetID, info.URL, info.Title)
	if err != nil {
		return // A download closes its page at once.
	}
	s.framesMu.Lock()
	_, open := s.openers[info.TargetID]
	s.framesMu.Unlock()
	if !open { // It closed meanwhile, before closedPage could know the tab.
		s.sessions.ForgetTab(tab)
		s.cleanUpTab(tab.ID)
		return
	}
	for _, f := range s.frames(ctx, tab) { // Those that were there before the session.
		s.framesMu.Lock()
		s.frameTabs[f.id] = tab.ID
		s.framesMu.Unlock()
	}
	var now struct {
		TargetInfo struct {
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"targetInfo"`
	}
	if s.sendFrame(ctx, "", "Target.getTargetInfo", map[string]any{"targetId": info.TargetID}, &now) == nil {
		s.sessions.UpdateTabMeta(tab.ID, func(t *session.Tab) { t.URL, t.Title = now.TargetInfo.URL, now.TargetInfo.Title })
	}
}

// closedPage forgets a tab that closed without tab_close.
func (s *Server) closedPage(params json.RawMessage) {
	var p struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(params, &p) != nil {
		return
	}
	if tab, ok := s.sessions.LookupByTarget(p.TargetID); ok {
		s.sessions.ForgetTab(tab)
		go s.cleanUpTab(tab.ID)
	}
}

// cleanUpTab drops everything the server keeps for a tab.
func (s *Server) cleanUpTab(tabID string) {
	s.media.StopVideoForTab(tabID)
	s.media.StopAudioForTab(tabID)
	s.events.ClearTab(tabID)
	s.clearTabDOMMirror(tabID)
	s.forgetFrames(tabID)
}
