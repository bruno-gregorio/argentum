package mcp

import (
	"context"
	"encoding/json"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// awaitFrame waits, for up to 250 ms, until a document has drawn what earlier calls changed.
func (s *Server) awaitFrame(ctx context.Context, f pageFrame) {
	ctx, cancel := context.WithTimeout(ctx, 250*time.Millisecond)
	defer cancel()
	if world, err := s.frameWorld(ctx, f); err == nil {
		_, _ = s.evaluate(ctx, f.session, map[string]any{"contextId": world,
			"expression": `new Promise(done => requestAnimationFrame(() => requestAnimationFrame(() => done(0))))`})
	}
}

func sleep(ctx context.Context, d time.Duration) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// documentID identifies the document a tab shows. It changes when the page loads again.
func (s *Server) documentID(ctx context.Context, tab *session.Tab) string {
	var tree struct {
		FrameTree struct {
			Frame struct {
				LoaderID string `json:"loaderId"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	_ = s.sendFrame(ctx, tab.SessionID, "Page.getFrameTree", nil, &tree)
	return tree.FrameTree.Frame.LoaderID
}

// waitParsed waits, for up to 15 seconds, until the tab's document is parsed. started, if given, says
// whether the tab already shows the document to wait for. A dialog or a login prompt ends the wait.
func (s *Server) waitParsed(ctx context.Context, tab *session.Tab, started func() bool) error {
	if s.browser == nil {
		return nil
	}
	dialog := s.runtimeFor(tab.ID).waitsForDialog()
	waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	go func() {
		select {
		case <-dialog:
			cancel()
		case <-waitCtx.Done():
		}
	}()
	for {
		if started == nil || started() {
			started = nil
			var state string
			if raw, err := s.evalIsolated(waitCtx, tab, `document.readyState`); err == nil &&
				json.Unmarshal(raw, &state) == nil && (state == "interactive" || state == "complete") {
				return nil
			}
		} else if s.authPending(tab) {
			return nil
		}
		if sleep(waitCtx, 40*time.Millisecond) != nil {
			return ctx.Err()
		}
	}
}

// authPending reports whether a login prompt of the tab waits for an answer.
func (s *Server) authPending(tab *session.Tab) bool {
	_, ok := s.events.LatestPending("*", tab.ID, events.KindAuthRequired)
	return ok
}

// moveInHistory goes back (-1) or forward (1), and waits for that page. It does nothing at either end.
func (s *Server) moveInHistory(ctx context.Context, tab *session.Tab, by int) error {
	if s.browser == nil {
		return nil
	}
	type history struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID int `json:"id"`
		} `json:"entries"`
	}
	raw, err := s.browser.Send(ctx, tab.SessionID, "Page.getNavigationHistory", nil)
	if err != nil {
		return err
	}
	var h history
	if err := json.Unmarshal(raw, &h); err != nil {
		return err
	}
	to := h.CurrentIndex + by
	if to < 0 || to >= len(h.Entries) {
		return nil
	}
	if _, err := s.browser.Send(ctx, tab.SessionID, "Page.navigateToHistoryEntry", map[string]any{"entryId": h.Entries[to].ID}); err != nil {
		return err
	}
	return s.waitParsed(ctx, tab, func() bool {
		var now history
		return s.sendFrame(ctx, tab.SessionID, "Page.getNavigationHistory", nil, &now) == nil && now.CurrentIndex == to
	})
}

// waitScrollEnd waits until what was under the pointer before a scroll stops moving.
func (s *Server) waitScrollEnd(ctx context.Context, tab *session.Tab, node nodeRef) {
	var last []float64
	steady := 0
	for deadline := time.Now().Add(settleTimeout); steady < 2 && time.Now().Before(deadline); {
		if sleep(ctx, settleStep) != nil {
			return
		}
		var box boxModel
		if s.sendFrame(ctx, node.session, "DOM.getBoxModel", map[string]any{"backendNodeId": node.backendID}, &box) != nil {
			return // Lists drop rows that leave the view.
		}
		quad, err := s.sessionToPage(ctx, tab, node.session, box.Model.Border)
		if err != nil {
			return
		}
		if last != nil && sameQuad(quad, last) {
			steady++
		} else {
			steady = 0
		}
		last = quad
	}
}

// awaitPaint waits until the page and its iframes have drawn what earlier calls changed. One that
// draws nothing, such as an iframe outside the viewport, is not waited for long.
func (s *Server) awaitPaint(ctx context.Context, tab *session.Tab) {
	if s.browser == nil || s.dialogOpen(tab.ID) {
		return
	}
	drawn := make(chan struct{})
	seen := make(map[string]bool)
	for _, f := range s.frames(ctx, tab) {
		if seen[f.session] {
			continue // Frames of one process draw together.
		}
		seen[f.session] = true
		go func() {
			s.awaitFrame(ctx, f)
			drawn <- struct{}{}
		}()
	}
	for range seen {
		<-drawn
	}
}
