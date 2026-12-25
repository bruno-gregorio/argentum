package mcp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/input"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

const (
	settleStep    = 30 * time.Millisecond   // Between two looks at an element's position.
	settleTimeout = 1500 * time.Millisecond // An element that never stops, as in a game, is used where it is.
)

// targetPoint is where a tool acts. For an element, it also says where that is for the element's own
// session, to check what is there.
type targetPoint struct {
	X, Y           float64
	node           nodeRef
	localX, localY float64
}

// findElement returns the element given by a ref, or else by a CSS selector.
func (s *Server) findElement(ctx context.Context, tab *session.Tab, ref, selector string) (nodeRef, error) {
	if s.browser == nil {
		return nodeRef{}, errors.New("browser unavailable")
	}
	if ref != "" {
		node, ok := s.refNode(tab, ref)
		if !ok {
			return node, fmt.Errorf("unknown element ref %q (call page_snapshot first)", ref)
		}
		return node, nil
	}
	if selector == "" {
		return nodeRef{}, errors.New("either ref or selector is required")
	}
	return s.findNode(ctx, tab, selector)
}

// scrollIntoView scrolls an element into view, waits until it stops moving, and returns the first of
// its boxes that is in the viewport, in page coordinates and in those of its session. Text that wraps
// has one box per line.
func (s *Server) scrollIntoView(ctx context.Context, tab *session.Tab, node nodeRef) (page, local []float64, err error) {
	scroll := func() error {
		return s.sendFrame(ctx, node.session, "DOM.scrollIntoViewIfNeeded", map[string]any{"backendNodeId": node.backendID}, nil)
	}
	vpW, vpH := s.tabViewport(ctx, tab)
	var frame pageFrame
	for _, f := range s.frames(ctx, tab) {
		if f.session == node.session {
			frame = f // Any frame of the session, as they draw together.
			break
		}
	}
	var last []float64
	steady := 0
	_ = scroll()
	for deadline := time.Now().Add(settleTimeout); ; {
		page, local, err = s.visibleQuad(ctx, tab, node, vpW, vpH)
		if err == nil && sameQuad(page, last) {
			if steady++; steady == 2 {
				return page, local, nil
			}
		} else {
			steady = 0
		}
		last = page
		if time.Now().After(deadline) {
			return page, local, err
		}
		if err != nil { // It may still be opening, or have moved out of view.
			_ = scroll()
		}
		s.awaitFrame(ctx, frame) // On a busy computer, an animation can take long to move.
		if err := sleep(ctx, settleStep); err != nil {
			return nil, nil, err
		}
	}
}

func sameQuad(a, b []float64) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if math.Abs(a[i]-b[i]) > 0.5 {
			return false
		}
	}
	return true
}

// visibleQuad returns the first box of an element that is at least partly in the viewport.
func (s *Server) visibleQuad(ctx context.Context, tab *session.Tab, node nodeRef, vpW, vpH float64) (page, local []float64, err error) {
	var res struct {
		Quads [][]float64 `json:"quads"`
	}
	if err := s.sendFrame(ctx, node.session, "DOM.getContentQuads", map[string]any{"backendNodeId": node.backendID}, &res); err != nil {
		if strings.Contains(err.Error(), "No node") {
			return nil, nil, errors.New("the element is gone; take a new page_snapshot")
		}
		return nil, nil, errors.New("the element is not visible: it has no box on the page")
	}
	outside := false
	for _, quad := range res.Quads {
		if len(quad) < 8 {
			continue
		}
		moved, err := s.sessionToPage(ctx, tab, node.session, quad)
		if err != nil {
			return nil, nil, err
		}
		box := quadBounds(moved)
		if box.Width < 1 || box.Height < 1 {
			continue
		}
		if in := box.within(vpW, vpH); in.Width < 1 || in.Height < 1 {
			outside = true
			continue
		}
		return moved, quad, nil
	}
	if outside {
		return nil, nil, errors.New("the element is outside the viewport and cannot be scrolled into it")
	}
	return nil, nil, errors.New("the element is not visible: it has no size. Lists often keep such a copy of an option next to the one they show")
}

// quadBounds returns the box around the corners of a quad.
func quadBounds(quad []float64) boxBounds {
	minX, maxX := quad[0], quad[0]
	minY, maxY := quad[1], quad[1]
	for i := 0; i+1 < len(quad); i += 2 {
		minX, maxX = min(minX, quad[i]), max(maxX, quad[i])
		minY, maxY = min(minY, quad[i+1]), max(maxY, quad[i+1])
	}
	return boxBounds{X: minX, Y: minY, Width: maxX - minX, Height: maxY - minY}
}

// within returns the part of a box that is in the viewport.
func (b boxBounds) within(vpW, vpH float64) boxBounds {
	left, top := max(b.X, 0), max(b.Y, 0)
	right, bottom := min(b.X+b.Width, vpW), min(b.Y+b.Height, vpH)
	return boxBounds{X: left, Y: top, Width: max(right-left, 0), Height: max(bottom-top, 0)}
}

// elementPoint scrolls an element into view and returns the center of its visible part.
func (s *Server) elementPoint(ctx context.Context, tab *session.Tab, node nodeRef) (targetPoint, error) {
	page, local, err := s.scrollIntoView(ctx, tab, node)
	if err != nil {
		return targetPoint{}, err
	}
	vpW, vpH := s.tabViewport(ctx, tab)
	box := quadBounds(page)
	in := box.within(vpW, vpH)
	// Where the center of the visible part lies along each side, which holds in both coordinates.
	u, v := (in.X+in.Width/2-box.X)/box.Width, (in.Y+in.Height/2-box.Y)/box.Height
	at := func(q []float64) (x, y float64) {
		return q[0] + u*(q[2]-q[0]) + v*(q[6]-q[0]), q[1] + u*(q[3]-q[1]) + v*(q[7]-q[1])
	}
	p := targetPoint{node: node}
	p.X, p.Y = at(page)
	p.localX, p.localY = at(local)
	return p, nil
}

// resolveTargetPoint returns the point that ref, selector, or x and y name. It scrolls an element
// into view first.
func (s *Server) resolveTargetPoint(ctx context.Context, tab *session.Tab, args map[string]any) (targetPoint, error) {
	if ref, sel := argStr(args, "ref"), argStr(args, "selector"); ref != "" || sel != "" {
		node, err := s.findElement(ctx, tab, ref, sel)
		if err != nil {
			return targetPoint{}, err
		}
		return s.elementPoint(ctx, tab, node)
	}
	x, okX := argFloat(args, "x")
	y, okY := argFloat(args, "y")
	if !okX || !okY {
		return targetPoint{}, errors.New("x and y (or ref / selector) are required")
	}
	unit := argStr(args, "coord_unit")
	var vpW, vpH float64
	if strings.EqualFold(unit, "percent") || unit == "%" || strings.EqualFold(unit, "pct") {
		vpW, vpH = s.tabViewport(ctx, tab)
	}
	x, y, err := input.ResolveCoords(x, y, unit, vpW, vpH)
	return targetPoint{X: x, Y: y}, err
}

// domNode is the part of a CDP node that tells elements apart.
type domNode struct {
	BackendNodeID   int64     `json:"backendNodeId"`
	LocalName       string    `json:"localName"`
	FrameID         string    `json:"frameId"`
	Attributes      []string  `json:"attributes"`
	Children        []domNode `json:"children"`
	ShadowRoots     []domNode `json:"shadowRoots"`
	PseudoElements  []domNode `json:"pseudoElements"`
	ContentDocument *domNode  `json:"contentDocument"`
}

func (n *domNode) contains(id int64) bool {
	if n.BackendNodeID == id || n.ContentDocument != nil && n.ContentDocument.contains(id) {
		return true
	}
	for _, list := range [][]domNode{n.Children, n.ShadowRoots, n.PseudoElements} {
		for i := range list {
			if list[i].contains(id) {
				return true
			}
		}
	}
	return false
}

// tag returns a short start tag, such as <div id="cover" class="modal">.
func (n *domNode) tag() string {
	out := "<" + n.LocalName
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		if name, value := n.Attributes[i], []rune(n.Attributes[i+1]); name == "id" || name == "class" || name == "role" {
			out += fmt.Sprintf(" %s=%q", name, string(value[:min(len(value), 80)]))
		}
	}
	return out + ">"
}

func (s *Server) describe(ctx context.Context, sessionID string, id int64) (domNode, error) {
	var res struct {
		Node domNode `json:"node"`
	}
	err := s.sendFrame(ctx, sessionID, "DOM.describeNode", map[string]any{"backendNodeId": id, "depth": -1, "pierce": true}, &res)
	return res.Node, err
}

// nodeAtLocal returns the node drawn at a point given in a session's coordinates.
func (s *Server) nodeAtLocal(ctx context.Context, sessionID string, x, y float64) (int64, error) {
	var lm struct {
		Viewport struct {
			PageX float64 `json:"pageX"`
			PageY float64 `json:"pageY"`
		} `json:"cssLayoutViewport"`
	}
	if err := s.sendFrame(ctx, sessionID, "Page.getLayoutMetrics", nil, &lm); err != nil {
		return 0, err
	}
	var hit struct {
		BackendNodeID int64 `json:"backendNodeId"`
	}
	err := s.sendFrame(ctx, sessionID, "DOM.getNodeForLocation", map[string]any{ // Counts from the top of the document.
		"x": int(math.Floor(x + lm.Viewport.PageX)), "y": int(math.Floor(y + lm.Viewport.PageY)),
	}, &hit)
	return hit.BackendNodeID, err
}

// coveredBy names the element that is in front of the one at p, or returns "".
func (s *Server) coveredBy(ctx context.Context, p targetPoint) string {
	if p.node.backendID == 0 {
		return ""
	}
	hit, err := s.nodeAtLocal(ctx, p.node.session, p.localX, p.localY)
	if err != nil || hit == 0 || hit == p.node.backendID {
		return ""
	}
	if target, err := s.describe(ctx, p.node.session, p.node.backendID); err != nil || target.contains(hit) {
		return ""
	}
	front, err := s.describe(ctx, p.node.session, hit)
	if err != nil || front.contains(p.node.backendID) { // The click goes to a parent, such as a label.
		return ""
	}
	if front.LocalName == "" {
		return "another element"
	}
	return front.tag()
}

// nodeAt returns the node drawn at a point of the page, inside iframes too.
func (s *Server) nodeAt(ctx context.Context, tab *session.Tab, x, y float64) (nodeRef, error) {
	sessionID := tab.SessionID
	for {
		id, err := s.nodeAtLocal(ctx, sessionID, x, y)
		if err != nil {
			return nodeRef{}, err
		}
		node := nodeRef{backendID: id, session: sessionID}
		var el describedNode
		if s.sendFrame(ctx, sessionID, "DOM.describeNode", map[string]any{"backendNodeId": id}, &el) != nil {
			return node, nil
		}
		child, ok := s.childSessions(sessionID)[el.Node.FrameID]
		if !ok || el.Node.FrameID == "" {
			return node, nil
		}
		// Map the point into the iframe by where its corners are.
		q, err := s.leaveFrame(ctx, sessionID, el.Node.FrameID, []float64{0, 0, 1, 0, 0, 1})
		if err != nil {
			return node, nil
		}
		ax, ay, bx, by := q[2]-q[0], q[3]-q[1], q[4]-q[0], q[5]-q[1]
		det := ax*by - ay*bx
		if math.Abs(det) < 1e-9 {
			return node, nil
		}
		dx, dy := x-q[0], y-q[1]
		x, y, sessionID = (dx*by-dy*bx)/det, (dy*ax-dx*ay)/det, child
	}
}
