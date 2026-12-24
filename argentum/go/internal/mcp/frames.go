package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/dommirror"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// Chromium runs iframes from other sites, and sandboxed ones, in their own processes. Each is a
// separate CDP session with its own node IDs and coordinates, and commands sent to the tab's session
// do not see them. This file tracks those sessions and hides the difference from the tools.

// frameTimeout bounds work in one iframe, so that a stuck one does not hold up the page.
const frameTimeout = 2 * time.Second

// frameSession is the CDP session of an iframe that runs in another process.
type frameSession struct {
	tabID   string
	parent  string // Session that holds the <iframe> element.
	frameID string
}

// nodeRef identifies a DOM node. Backend IDs are only unique within a session.
type nodeRef struct {
	backendID int64
	session   string
}

// pageFrame is one document of a tab. The first is the page itself.
type pageFrame struct {
	id      string
	url     string
	session string
	owner   string // Session that holds its <iframe> element; empty for the page itself.
}

// trackFrames keeps frame sessions up to date from CDP events, which arrive in order.
func (s *Server) trackFrames(method, sessionID string, tab *session.Tab, params json.RawMessage) {
	switch method {
	case "Target.attachedToTarget":
		var p struct {
			SessionID  string `json:"sessionId"`
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Type     string `json:"type"`
			} `json:"targetInfo"`
		}
		if tab == nil || json.Unmarshal(params, &p) != nil || p.TargetInfo.Type != "iframe" {
			return
		}
		s.framesMu.Lock()
		s.frameSessions[p.SessionID] = frameSession{tabID: tab.ID, parent: sessionID, frameID: p.TargetInfo.TargetID}
		s.frameTabs[p.TargetInfo.TargetID] = tab.ID
		s.framesMu.Unlock()
		go s.prepareFrame(tab, p.SessionID)

	case "Target.detachedFromTarget":
		var p struct {
			SessionID string `json:"sessionId"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.framesMu.Lock()
			delete(s.frameSessions, p.SessionID)
			s.framesMu.Unlock()
		}

	case "Page.frameAttached", "Page.frameDetached":
		var p struct {
			FrameID string `json:"frameId"`
			Reason  string `json:"reason"`
		}
		if tab == nil || json.Unmarshal(params, &p) != nil {
			return
		}
		s.framesMu.Lock()
		if method == "Page.frameAttached" {
			s.frameTabs[p.FrameID] = tab.ID
		} else if p.Reason != "swap" {
			delete(s.frameTabs, p.FrameID)
		}
		s.framesMu.Unlock()
		s.scheduleDOMMirrorSync(tab)
	}
}

// prepareFrame gives a new frame session what the tab's own session has.
func (s *Server) prepareFrame(tab *session.Tab, sessionID string) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	send := func(method string, params any) { _, _ = s.browser.Send(ctx, sessionID, method, params) }
	send("Target.setAutoAttach", session.AutoAttachFrames())
	send("Page.enable", nil)
	send("DOM.enable", nil)
	send("Page.setInterceptFileChooserDialog", map[string]any{"enabled": true})

	rt := s.runtimeFor(tab.ID)
	rt.mu.Lock()
	network, console, conditions := rt.networkOn, rt.consoleOn, rt.netConditions
	rt.mu.Unlock()
	if network || conditions != nil {
		send("Network.enable", nil)
	}
	if conditions != nil {
		send("Network.emulateNetworkConditions", conditions)
	}
	if console {
		send("Log.enable", nil)
		send("Runtime.enable", nil)
	}
	s.scheduleDOMMirrorSync(tab)
}

// tabOfFrameSession returns the tab that an iframe's session belongs to.
func (s *Server) tabOfFrameSession(sessionID string) (*session.Tab, bool) {
	fs, ok := s.frameSession(sessionID)
	if !ok {
		return nil, false
	}
	return s.sessions.GetTab(fs.tabID)
}

// tabOfFrame returns the tab that shows a frame, whether it is the page or an iframe.
func (s *Server) tabOfFrame(frameID string) (*session.Tab, bool) {
	if tab, ok := s.sessions.LookupByTarget(frameID); ok {
		return tab, true
	}
	s.framesMu.Lock()
	tabID := s.frameTabs[frameID]
	s.framesMu.Unlock()
	return s.sessions.GetTab(tabID)
}

func (s *Server) frameSession(sessionID string) (frameSession, bool) {
	s.framesMu.Lock()
	defer s.framesMu.Unlock()
	fs, ok := s.frameSessions[sessionID]
	return fs, ok
}

// childSessions maps the frame IDs of iframes in session's document tree to their own sessions.
func (s *Server) childSessions(parent string) map[string]string {
	s.framesMu.Lock()
	defer s.framesMu.Unlock()
	out := make(map[string]string)
	for id, fs := range s.frameSessions {
		if fs.parent == parent {
			out[fs.frameID] = id
		}
	}
	return out
}

// tabSessions returns the sessions of a tab and all its iframes.
func (s *Server) tabSessions(tab *session.Tab) []string {
	s.framesMu.Lock()
	defer s.framesMu.Unlock()
	out := []string{tab.SessionID}
	for id, fs := range s.frameSessions {
		if fs.tabID == tab.ID {
			out = append(out, id)
		}
	}
	return out
}

func (s *Server) forgetFrames(tabID string) {
	s.framesMu.Lock()
	defer s.framesMu.Unlock()
	for id, fs := range s.frameSessions {
		if fs.tabID == tabID {
			delete(s.frameSessions, id)
		}
	}
	for id, owner := range s.frameTabs {
		if owner == tabID {
			delete(s.frameTabs, id)
		}
	}
}

// frames lists the tab's documents, the page itself first.
func (s *Server) frames(ctx context.Context, tab *session.Tab) []pageFrame {
	type frameTree struct {
		Frame struct {
			ID  string `json:"id"`
			URL string `json:"url"`
		} `json:"frame"`
		ChildFrames []json.RawMessage `json:"childFrames"`
	}
	var out []pageFrame
	var visit func(sessionID, owner string)
	visit = func(sessionID, owner string) {
		var res struct {
			FrameTree json.RawMessage `json:"frameTree"`
		}
		if s.sendFrame(ctx, sessionID, "Page.getFrameTree", nil, &res) != nil {
			return
		}
		remote := s.childSessions(sessionID)
		var walk func(raw json.RawMessage, owner string)
		walk = func(raw json.RawMessage, owner string) {
			var t frameTree
			if json.Unmarshal(raw, &t) != nil {
				return
			}
			if _, elsewhere := remote[t.Frame.ID]; elsewhere {
				return
			}
			out = append(out, pageFrame{id: t.Frame.ID, url: t.Frame.URL, session: sessionID, owner: owner})
			for _, child := range t.ChildFrames {
				walk(child, sessionID)
			}
		}
		walk(res.FrameTree, owner)
		for _, child := range remote {
			visit(child, sessionID)
		}
	}
	visit(tab.SessionID, "")
	return out
}

func (s *Server) sendFrame(ctx context.Context, sessionID, method string, params, into any) error {
	ctx, cancel := context.WithTimeout(ctx, frameTimeout)
	defer cancel()
	raw, err := s.browser.Send(ctx, sessionID, method, params)
	if err != nil || into == nil {
		return err
	}
	return json.Unmarshal(raw, into)
}

// frameWorld returns the context of Argentum's isolated world in a frame.
func (s *Server) frameWorld(ctx context.Context, f pageFrame) (int, error) {
	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	err := s.sendFrame(ctx, f.session, "Page.createIsolatedWorld", map[string]any{
		"frameId": f.id, "worldName": "argentum_isolated", "grantUniveralAccess": true,
	}, &world)
	return world.ExecutionContextID, err
}

// evalInFrame runs expr in a frame and returns its value.
func (s *Server) evalInFrame(ctx context.Context, tab *session.Tab, f pageFrame, expr string) (json.RawMessage, error) {
	if f.owner == "" {
		return s.evalIsolated(ctx, tab, expr)
	}
	ctx, cancel := context.WithTimeout(ctx, frameTimeout)
	defer cancel()
	world, err := s.frameWorld(ctx, f)
	if err != nil {
		return nil, err
	}
	return s.evaluate(ctx, f.session, map[string]any{"expression": expr, "contextId": world})
}

// evaluate runs Runtime.evaluate and turns a page exception into an error.
func (s *Server) evaluate(ctx context.Context, sessionID string, params map[string]any) (json.RawMessage, error) {
	params["awaitPromise"], params["returnByValue"] = true, true
	raw, err := s.browser.Send(ctx, sessionID, "Runtime.evaluate", params)
	if err != nil {
		return nil, err
	}
	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails json.RawMessage `json:"exceptionDetails"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, err
	}
	if len(res.ExceptionDetails) > 0 {
		return nil, fmt.Errorf("js exception: %s", res.ExceptionDetails)
	}
	return res.Result.Value, nil
}

// evalStringInFrames runs expr, which returns JSON text, in each frame until visit returns false.
// The page's own failure is an error; iframes that fail are skipped.
func (s *Server) evalStringInFrames(ctx context.Context, tab *session.Tab, expr string, visit func(f pageFrame, jsonText []byte) bool) error {
	page := pageFrame{session: tab.SessionID}
	raw, err := s.evalIsolated(ctx, tab, expr)
	if err != nil {
		return err
	}
	var text string
	if json.Unmarshal(raw, &text) == nil && !visit(page, []byte(text)) {
		return nil
	}
	if s.browser == nil {
		return nil
	}
	for _, f := range s.frames(ctx, tab) {
		if f.owner == "" {
			continue
		}
		raw, err := s.evalInFrame(ctx, tab, f, expr)
		if err == nil && json.Unmarshal(raw, &text) == nil && !visit(f, []byte(text)) {
			return nil
		}
	}
	return nil
}

// trueInAnyFrame reports whether expr is true in the page or one of its iframes.
func (s *Server) trueInAnyFrame(ctx context.Context, tab *session.Tab, expr string) bool {
	if raw, err := s.evalIsolated(ctx, tab, expr); err == nil && string(raw) == "true" {
		return true
	}
	if s.browser == nil {
		return false
	}
	for _, f := range s.frames(ctx, tab) {
		if f.owner == "" {
			continue
		}
		if raw, err := s.evalInFrame(ctx, tab, f, expr); err == nil && string(raw) == "true" {
			return true
		}
	}
	return false
}

// findNode returns the first element matching a CSS selector, looking in the page and then in its
// iframes.
func (s *Server) findNode(ctx context.Context, tab *session.Tab, selector string) (nodeRef, error) {
	sel, _ := json.Marshal(selector)
	frames := s.frames(ctx, tab)
	if len(frames) == 0 {
		return nodeRef{}, errors.New("the page did not answer in time; try again")
	}
	for _, f := range frames {
		world, err := s.frameWorld(ctx, f)
		if err != nil {
			if f.owner == "" {
				return nodeRef{}, fmt.Errorf("cannot search the page: %w", err)
			}
			continue
		}
		var found struct {
			Result struct {
				ObjectID string `json:"objectId"`
			} `json:"result"`
			ExceptionDetails json.RawMessage `json:"exceptionDetails"`
		}
		if err := s.sendFrame(ctx, f.session, "Runtime.evaluate", map[string]any{
			"expression": fmt.Sprintf("document.querySelector(%s)", sel), "contextId": world,
		}, &found); err != nil {
			if f.owner == "" {
				return nodeRef{}, fmt.Errorf("cannot search the page: %w", err)
			}
			continue
		}
		if len(found.ExceptionDetails) > 0 {
			return nodeRef{}, fmt.Errorf("invalid selector %q", selector)
		}
		if found.Result.ObjectID == "" {
			continue
		}
		var node describedNode
		if s.sendFrame(ctx, f.session, "DOM.describeNode", map[string]any{"objectId": found.Result.ObjectID}, &node) == nil {
			return nodeRef{backendID: node.Node.BackendNodeID, session: f.session}, nil
		}
	}
	return nodeRef{}, fmt.Errorf("selector %q matched no element", selector)
}

type describedNode struct {
	Node struct {
		BackendNodeID   int64  `json:"backendNodeId"`
		FrameID         string `json:"frameId"`
		ContentDocument struct {
			BackendNodeID int64 `json:"backendNodeId"`
		} `json:"contentDocument"`
	} `json:"node"`
}

// refNode looks up a ref from page_snapshot.
func (s *Server) refNode(tab *session.Tab, ref string) (nodeRef, bool) {
	rt := s.runtimeFor(tab.ID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	n, ok := rt.refs[ref]
	return n, ok
}

// evalInNamedFrame runs expr in the iframe given by a ref or a CSS selector.
func (s *Server) evalInNamedFrame(ctx context.Context, tab *session.Tab, frame, expr string, pageWorld bool) (json.RawMessage, error) {
	if s.browser == nil {
		return nil, errors.New("browser unavailable")
	}
	node, ok := s.refNode(tab, frame)
	if !ok {
		var err error
		if node, err = s.findNode(ctx, tab, frame); err != nil {
			return nil, err
		}
	}
	var el describedNode
	if err := s.sendFrame(ctx, node.session, "DOM.describeNode", map[string]any{"backendNodeId": node.backendID, "pierce": true}, &el); err != nil {
		return nil, err
	}
	for _, f := range s.frames(ctx, tab) {
		if f.id != el.Node.FrameID || f.owner == "" {
			continue
		}
		params := map[string]any{"expression": expr}
		if !pageWorld {
			world, err := s.frameWorld(ctx, f)
			if err != nil {
				return nil, err
			}
			params["contextId"] = world
		} else if f.session == f.owner {
			// The session's default context is the parent page's, so take the iframe's from its document.
			var doc struct {
				Object struct {
					ObjectID string `json:"objectId"`
				} `json:"object"`
			}
			if err := s.sendFrame(ctx, f.session, "DOM.resolveNode", map[string]any{"backendNodeId": el.Node.ContentDocument.BackendNodeID}, &doc); err != nil {
				return nil, err
			}
			// Object IDs are "<isolate>.<context>.<object>".
			parts := strings.Split(doc.Object.ObjectID, ".")
			if len(parts) != 3 {
				return nil, errors.New("cannot find the iframe's page world")
			}
			params["contextId"] = json.Number(parts[1])
		}
		return s.evaluate(ctx, f.session, params)
	}
	return nil, fmt.Errorf("%q is not a loaded iframe", frame)
}

// boxModel holds quads as four x,y corners, clockwise from the top left.
type boxModel struct {
	Model struct {
		Content []float64 `json:"content"`
		Border  []float64 `json:"border"`
		Width   float64   `json:"width"`
		Height  float64   `json:"height"`
	} `json:"model"`
}

// nodeQuad returns a node's border box in page coordinates.
func (s *Server) nodeQuad(ctx context.Context, tab *session.Tab, n nodeRef) ([]float64, error) {
	var box boxModel
	if err := s.sendFrame(ctx, n.session, "DOM.getBoxModel", map[string]any{"backendNodeId": n.backendID}, &box); err != nil {
		return nil, fmt.Errorf("DOM.getBoxModel: %w", err)
	}
	if len(box.Model.Border) < 8 {
		return nil, errors.New("element has no bounding box")
	}
	return s.sessionToPage(ctx, tab, n.session, box.Model.Border)
}

// frameToPage converts points relative to a frame's viewport to page coordinates.
func (s *Server) frameToPage(ctx context.Context, tab *session.Tab, f pageFrame, points []float64) ([]float64, error) {
	if f.owner == "" {
		return points, nil
	}
	points, err := s.leaveFrame(ctx, f.owner, f.id, points)
	if err != nil {
		return nil, err
	}
	return s.sessionToPage(ctx, tab, f.owner, points)
}

// moveRectToPage rewrites el["rect"], a DOMRect relative to a frame's viewport, in page coordinates.
func (s *Server) moveRectToPage(ctx context.Context, tab *session.Tab, f pageFrame, el map[string]any) {
	rect, _ := el["rect"].(map[string]any)
	num := func(key string) float64 { v, _ := rect[key].(float64); return v }
	corners, err := s.frameToPage(ctx, tab, f, []float64{num("left"), num("top"), num("right"), num("bottom")})
	if err != nil {
		delete(el, "rect")
		return
	}
	left, top, right, bottom := corners[0], corners[1], corners[2], corners[3]
	el["rect"] = map[string]any{
		"x": left, "y": top, "left": left, "top": top, "right": right, "bottom": bottom,
		"width": right - left, "height": bottom - top,
	}
}

// sessionToPage converts points in a session's coordinates, which start at the outermost frame of
// its process, to page coordinates.
func (s *Server) sessionToPage(ctx context.Context, tab *session.Tab, sessionID string, points []float64) ([]float64, error) {
	for sessionID != tab.SessionID {
		fs, ok := s.frameSession(sessionID)
		if !ok {
			return nil, errors.New("the iframe is gone; take a new page_snapshot")
		}
		var err error
		if points, err = s.leaveFrame(ctx, fs.parent, fs.frameID, points); err != nil {
			return nil, err
		}
		sessionID = fs.parent
	}
	return points, nil
}

// leaveFrame converts points from inside an iframe to the coordinates of the session that holds its
// element, following any CSS transform on it.
func (s *Server) leaveFrame(ctx context.Context, ownerSession, frameID string, points []float64) ([]float64, error) {
	var owner struct {
		BackendNodeID int64 `json:"backendNodeId"`
	}
	if err := s.sendFrame(ctx, ownerSession, "DOM.getFrameOwner", map[string]any{"frameId": frameID}, &owner); err != nil {
		return nil, fmt.Errorf("DOM.getFrameOwner: %w", err)
	}
	var box boxModel
	if err := s.sendFrame(ctx, ownerSession, "DOM.getBoxModel", map[string]any{"backendNodeId": owner.BackendNodeID}, &box); err != nil {
		return nil, fmt.Errorf("DOM.getBoxModel: %w", err)
	}
	c, b, w, h := box.Model.Content, box.Model.Border, box.Model.Width, box.Model.Height
	if len(c) < 8 || len(b) < 8 || w <= 0 || h <= 0 {
		return nil, errors.New("the iframe is not visible")
	}
	// Width and Height are rounded. Without a scale, the true size is the distance between the corners.
	if side := math.Hypot(b[2]-b[0], b[3]-b[1]); math.Abs(side-w) <= 1 {
		w = side
	}
	if side := math.Hypot(b[6]-b[0], b[7]-b[1]); math.Abs(side-h) <= 1 {
		h = side
	}
	out := make([]float64, 0, len(points))
	for i := 0; i+1 < len(points); i += 2 {
		x, y := points[i], points[i+1]
		out = append(out,
			c[0]+x*(b[2]-b[0])/w+y*(b[6]-b[0])/h,
			c[1]+x*(b[3]-b[1])/w+y*(b[7]-b[1])/h)
	}
	return out, nil
}

// expandFrames fills in the documents of iframes that run in other processes.
func (s *Server) expandFrames(ctx context.Context, sessionID string, root *dommirror.CDPNode) {
	s.applyFormState(ctx, sessionID, root)
	remote := s.childSessions(sessionID)
	var walk func(n *dommirror.CDPNode)
	walk = func(n *dommirror.CDPNode) {
		if n.FrameID != "" && n.ContentDocument == nil && isFrameElement(n.NodeName) {
			var doc struct {
				Root *dommirror.CDPNode `json:"root"`
			}
			child, ok := remote[n.FrameID]
			if ok && s.sendFrame(ctx, child, "DOM.getDocument", map[string]any{"depth": -1, "pierce": true}, &doc) == nil && doc.Root != nil {
				s.expandFrames(ctx, child, doc.Root)
				n.ContentDocument = doc.Root
			} else {
				n.Attributes = append(n.Attributes, "data-ag-frame", "unavailable")
			}
			return
		}
		for i := range n.Children {
			walk(&n.Children[i])
		}
		for i := range n.ShadowRoots {
			walk(&n.ShadowRoots[i])
		}
		if n.ContentDocument != nil {
			walk(n.ContentDocument)
		}
		if n.TemplateContent != nil {
			walk(n.TemplateContent)
		}
	}
	walk(root)
}

// applyFormState replaces the attributes form fields started with by their current state, which is not
// part of the DOM tree. root must only hold nodes of the given session.
func (s *Server) applyFormState(ctx context.Context, sessionID string, root *dommirror.CDPNode) {
	fields := make(map[int64]*dommirror.CDPNode)
	var walk func(n *dommirror.CDPNode)
	walk = func(n *dommirror.CDPNode) {
		switch strings.ToUpper(n.NodeName) {
		case "INPUT", "TEXTAREA", "OPTION":
			fields[n.BackendNodeID] = n
		}
		for i := range n.Children {
			walk(&n.Children[i])
		}
		for i := range n.ShadowRoots {
			walk(&n.ShadowRoots[i])
		}
		if n.ContentDocument != nil {
			walk(n.ContentDocument)
		}
	}
	walk(root)
	if len(fields) == 0 {
		return
	}

	type rareStrings struct {
		Index []int `json:"index"`
		Value []int `json:"value"`
	}
	var snap struct {
		Documents []struct {
			Nodes struct {
				BackendNodeID  []int64     `json:"backendNodeId"`
				TextValue      rareStrings `json:"textValue"`
				InputValue     rareStrings `json:"inputValue"`
				InputChecked   rareStrings `json:"inputChecked"`
				OptionSelected rareStrings `json:"optionSelected"`
			} `json:"nodes"`
		} `json:"documents"`
		Strings []string `json:"strings"`
	}
	if s.sendFrame(ctx, sessionID, "DOMSnapshot.captureSnapshot", map[string]any{"computedStyles": []string{}}, &snap) != nil {
		return
	}
	for _, doc := range snap.Documents {
		field := func(i int) *dommirror.CDPNode {
			if i < 0 || i >= len(doc.Nodes.BackendNodeID) {
				return nil
			}
			return fields[doc.Nodes.BackendNodeID[i]]
		}
		on := make(map[int64]bool)
		for _, list := range [][]int{doc.Nodes.InputChecked.Index, doc.Nodes.OptionSelected.Index} {
			for _, i := range list {
				if f := field(i); f != nil {
					on[f.BackendNodeID] = true
				}
			}
		}
		for _, id := range doc.Nodes.BackendNodeID {
			if f := fields[id]; f != nil {
				switch {
				case strings.EqualFold(f.NodeName, "OPTION"):
					f.SetAttribute("selected", "", on[id])
				case strings.EqualFold(f.NodeName, "INPUT"):
					f.SetAttribute("checked", "", on[id])
				}
			}
		}
		for _, values := range []rareStrings{doc.Nodes.InputValue, doc.Nodes.TextValue} {
			for k, i := range values.Index {
				f := field(i)
				if f == nil || k >= len(values.Value) {
					continue
				}
				value := ""
				if v := values.Value[k]; v >= 0 && v < len(snap.Strings) {
					value = snap.Strings[v]
				}
				old, has := f.Attribute("value")
				kind, _ := f.Attribute("type")
				if value == old || !has && (strings.EqualFold(kind, "checkbox") || strings.EqualFold(kind, "radio")) {
					continue // Chromium reports "on" for a box without a value.
				}
				f.SetAttribute("value", value, true)
			}
		}
	}
}

// isFrameElement excludes <html>, which also has a frame ID.
func isFrameElement(name string) bool {
	switch strings.ToUpper(name) {
	case "IFRAME", "FRAME", "OBJECT", "EMBED":
		return true
	}
	return false
}

// snapshot returns the accessibility tree as lines, with each iframe's content indented below it.
func (s *Server) snapshot(ctx context.Context, tab *session.Tab, boxes bool) ([]string, map[string]nodeRef, error) {
	refs := make(map[string]nodeRef)
	inside := make(map[nodeRef]pageFrame) // <iframe> element -> its document
	frames := s.frames(ctx, tab)
	for _, f := range frames {
		var owner struct {
			BackendNodeID int64 `json:"backendNodeId"`
		}
		if f.owner != "" && s.sendFrame(ctx, f.owner, "DOM.getFrameOwner", map[string]any{"frameId": f.id}, &owner) == nil {
			inside[nodeRef{owner.BackendNodeID, f.owner}] = f
		}
	}

	var lines []string
	lineRefs := make(map[int]nodeRef)
	var visit func(ctx context.Context, f pageFrame, indent string) error
	visit = func(ctx context.Context, f pageFrame, indent string) error {
		var tree struct {
			Nodes []struct {
				NodeID           string   `json:"nodeId"`
				ChildIDs         []string `json:"childIds"`
				Ignored          bool     `json:"ignored"`
				BackendDOMNodeID int64    `json:"backendDOMNodeId"`
				Role             struct {
					Value any `json:"value"`
				} `json:"role"`
				Name struct {
					Value any `json:"value"`
				} `json:"name"`
				Properties []struct {
					Name  string `json:"name"`
					Value struct {
						Value any `json:"value"`
					} `json:"value"`
				} `json:"properties"`
			} `json:"nodes"`
		}
		params := map[string]any{}
		if f.id != "" {
			params["frameId"] = f.id
		}
		raw, err := s.browser.Send(ctx, f.session, "Accessibility.getFullAXTree", params)
		if err != nil {
			return fmt.Errorf("Accessibility.getFullAXTree: %w", err)
		}
		if err := json.Unmarshal(raw, &tree); err != nil {
			return err
		}
		// Chromium lists the nodes level by level. Follow the children for the order they are read in.
		index := make(map[string]int, len(tree.Nodes))
		for i, n := range tree.Nodes {
			index[n.NodeID] = i
		}
		order := make([]int, 0, len(tree.Nodes))
		seen := make([]bool, len(tree.Nodes))
		var follow func(i int)
		follow = func(i int) {
			if seen[i] {
				return
			}
			seen[i] = true
			order = append(order, i)
			for _, id := range tree.Nodes[i].ChildIDs {
				if child, ok := index[id]; ok {
					follow(child)
				}
			}
		}
		for i := range tree.Nodes {
			follow(i)
		}
		for _, i := range order {
			n := tree.Nodes[i]
			node := nodeRef{n.BackendDOMNodeID, f.session}
			child, isFrame := inside[node]
			if n.Ignored && !isFrame {
				continue
			}
			role, name := "", ""
			if n.Role.Value != nil {
				role = fmt.Sprint(n.Role.Value)
			}
			if n.Name.Value != nil {
				name = fmt.Sprint(n.Name.Value)
			}
			if (role == "" || role == "none" || role == "generic") && name == "" && !isFrame || role == "InlineTextBox" {
				continue // InlineTextBox repeats its StaticText, line by line.
			}
			state := ""
			for _, p := range n.Properties {
				if p.Name == "checked" {
					switch fmt.Sprint(p.Value.Value) {
					case "true":
						state = " checked"
					case "mixed":
						state = " checked=mixed"
					}
				}
				if p.Name == "selected" && fmt.Sprint(p.Value.Value) == "true" {
					state = " selected"
				}
			}
			if n.BackendDOMNodeID > 0 {
				ref := fmt.Sprintf("e%d", len(refs)+1)
				refs[ref] = node
				lineRefs[len(lines)] = node
				lines = append(lines, fmt.Sprintf("%s[%s] %s %q%s", indent, ref, role, name, state))
			} else {
				lines = append(lines, fmt.Sprintf("%s%s %q", indent, role, name))
			}
			if isFrame {
				delete(inside, node)
				childCtx, cancel := context.WithTimeout(ctx, frameTimeout)
				if visit(childCtx, child, indent+"  ") != nil {
					lines = append(lines, indent+"  (iframe unavailable)")
				}
				cancel()
			}
		}
		return nil
	}
	page := pageFrame{session: tab.SessionID}
	if len(frames) > 0 {
		page = frames[0]
	}
	if err := visit(ctx, page, ""); err != nil {
		return nil, nil, err
	}
	if boxes {
		for i, node := range lineRefs {
			if box, err := s.nodeBox(ctx, tab, node); err == nil { // Text and hidden elements have none.
				lines[i] += fmt.Sprintf(" (x=%.0f y=%.0f w=%.0f h=%.0f)", box.X, box.Y, box.Width, box.Height)
			}
		}
	}
	return lines, refs, nil
}
