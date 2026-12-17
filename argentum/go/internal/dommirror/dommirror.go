package dommirror

import (
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
	"unicode/utf8"
)

// CDPNode mirrors a node returned by CDP DOM.getDocument({depth: -1, pierce: true}).
type CDPNode struct {
	NodeID          int64     `json:"nodeId"`
	BackendNodeID   int64     `json:"backendNodeId"`
	NodeType        int       `json:"nodeType"`
	NodeName        string    `json:"nodeName"`
	LocalName       string    `json:"localName"`
	NodeValue       string    `json:"nodeValue"`
	Attributes      []string  `json:"attributes"`
	Children        []CDPNode `json:"children"`
	ShadowRoots     []CDPNode `json:"shadowRoots"`
	ShadowRootType  string    `json:"shadowRootType"`
	ContentDocument *CDPNode  `json:"contentDocument"`
	TemplateContent *CDPNode  `json:"templateContent"`
	FrameID         string    `json:"frameId"`

	// SessionID is set on the document of an iframe that has its own CDP session.
	SessionID string `json:"-"`
}

// Attribute returns the value of an attribute and whether the node has it.
func (n *CDPNode) Attribute(name string) (string, bool) {
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		if n.Attributes[i] == name {
			return n.Attributes[i+1], true
		}
	}
	return "", false
}

// SetAttribute sets an attribute, or removes it if present is false.
func (n *CDPNode) SetAttribute(name, value string, present bool) {
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		if n.Attributes[i] == name {
			if present {
				n.Attributes[i+1] = value
			} else {
				n.Attributes = append(n.Attributes[:i], n.Attributes[i+2:]...)
			}
			return
		}
	}
	if present {
		n.Attributes = append(n.Attributes, name, value)
	}
}

// SerializeOptions configures how a Blink DOM tree is serialized into read-only XML.
type SerializeOptions struct {
	TabID    string
	URL      string
	Revision int64
	Prune    bool
}

// SerializeResult holds the serialized XML bytes, d-prefixed element refs, and size metrics.
type SerializeResult struct {
	XML  []byte
	Refs map[string]int64
	// RefSessions holds the CDP session of each ref that is not in the page's own session.
	RefSessions map[string]string
	Lines       int
	Bytes       int
}

const (
	maxTextNodeBytes = 4096
	maxDataURIBases  = 96
	maxSVGAttrBytes  = 160
)

// SerializeXML converts a CDP DOM tree into indented, well-formed XML 1.0 with data-ag-ref="dN" attributes.
func SerializeXML(root CDPNode, opts SerializeOptions) SerializeResult {
	var buf bytes.Buffer
	refs := make(map[string]int64)
	refSessions := make(map[string]string)
	refIdx := 0

	buf.WriteString(`<?xml version="1.0" encoding="UTF-8"?>`)
	buf.WriteByte('\n')
	buf.WriteString(fmt.Sprintf(
		"<!-- READ-ONLY Argentum DOM mirror (tab_id=%s, rev=%d, url=%s). Edits to this file do NOT modify the page. -->\n",
		sanitizeComment(opts.TabID),
		opts.Revision,
		sanitizeComment(opts.URL),
	))

	w := &xmlWriter{
		buf:         &buf,
		refs:        refs,
		refSessions: refSessions,
		refIdx:      &refIdx,
		prune:       opts.Prune,
	}
	w.writeNode(root, 0)
	if buf.Len() > 0 && buf.Bytes()[buf.Len()-1] != '\n' {
		buf.WriteByte('\n')
	}

	out := buf.Bytes()
	lines := bytes.Count(out, []byte{'\n'})
	return SerializeResult{
		XML:         out,
		Refs:        refs,
		RefSessions: refSessions,
		Lines:       lines,
		Bytes:       len(out),
	}
}

type xmlWriter struct {
	buf         *bytes.Buffer
	refs        map[string]int64
	refSessions map[string]string
	session     string
	refIdx      *int
	prune       bool
}

func (w *xmlWriter) writeIndent(depth int) {
	for i := 0; i < depth; i++ {
		w.buf.WriteString("  ")
	}
}

func (w *xmlWriter) writeNode(n CDPNode, depth int) {
	switch n.NodeType {
	case 9, 11: // Document / DocumentFragment
		for _, ch := range n.Children {
			w.writeNode(ch, depth)
		}
		return
	case 8, 10: // Comment / DocumentType
		return
	case 3: // Text
		txt := sanitizeXMLText(n.NodeValue)
		if w.prune {
			txt = strings.TrimSpace(txt)
			if txt == "" {
				return
			}
			if len(txt) > maxTextNodeBytes {
				txt = txt[:maxTextNodeBytes] + "..."
			}
		} else if txt == "" {
			return
		}
		w.writeIndent(depth)
		_ = xml.EscapeText(w.buf, []byte(txt))
		w.buf.WriteByte('\n')
		return
	case 1: // Element
	default:
		return
	}

	tag := n.LocalName
	if tag == "" {
		tag = n.NodeName
	}
	tag = sanitizeXMLName(strings.ToLower(tag), "element")
	if w.prune && (tag == "script" || tag == "style" || tag == "noscript") {
		return
	}

	w.writeIndent(depth)
	w.buf.WriteByte('<')
	w.buf.WriteString(tag)

	if n.BackendNodeID > 0 {
		*w.refIdx++
		ref := fmt.Sprintf("d%d", *w.refIdx)
		w.refs[ref] = n.BackendNodeID
		if w.session != "" {
			w.refSessions[ref] = w.session
		}
		w.buf.WriteString(` data-ag-ref="`)
		w.buf.WriteString(ref)
		w.buf.WriteByte('"')
	}

	seenAttrs := map[string]bool{"data-ag-ref": true}
	for i := 0; i+1 < len(n.Attributes); i += 2 {
		rawKey := n.Attributes[i]
		rawVal := n.Attributes[i+1]
		key := sanitizeXMLName(rawKey, "attr")
		if seenAttrs[key] {
			continue
		}
		seenAttrs[key] = true
		val := sanitizeXMLText(rawVal)
		if w.prune {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(val)), "data:") && len(val) > maxDataURIBases {
				val = val[:maxDataURIBases] + "...(pruned)"
			} else if tag == "path" && key == "d" && len(val) > maxSVGAttrBytes {
				val = val[:maxSVGAttrBytes] + "...(pruned)"
			} else if (tag == "polygon" || tag == "polyline") && key == "points" && len(val) > maxSVGAttrBytes {
				val = val[:maxSVGAttrBytes] + "...(pruned)"
			}
		}
		w.buf.WriteByte(' ')
		w.buf.WriteString(key)
		w.buf.WriteString(`="`)
		_ = xml.EscapeText(w.buf, []byte(val))
		w.buf.WriteByte('"')
	}

	// Single short text child inline formatting for clean rg/grep searches.
	if len(n.ShadowRoots) == 0 && n.ContentDocument == nil && n.TemplateContent == nil && len(n.Children) == 1 && n.Children[0].NodeType == 3 {
		txt := sanitizeXMLText(n.Children[0].NodeValue)
		if w.prune {
			txt = strings.TrimSpace(txt)
			if len(txt) > maxTextNodeBytes {
				txt = txt[:maxTextNodeBytes] + "..."
			}
		}
		if txt == "" {
			w.buf.WriteString("/>\n")
			return
		}
		if !strings.ContainsRune(txt, '\n') && len(txt) <= 160 {
			w.buf.WriteByte('>')
			_ = xml.EscapeText(w.buf, []byte(txt))
			w.buf.WriteString("</")
			w.buf.WriteString(tag)
			w.buf.WriteString(">\n")
			return
		}
	}

	hasBody := len(n.Children) > 0 || len(n.ShadowRoots) > 0 || n.ContentDocument != nil || n.TemplateContent != nil
	if !hasBody {
		w.buf.WriteString("/>\n")
		return
	}

	w.buf.WriteString(">\n")
	if n.ContentDocument != nil {
		// An iframe's own children are only a fallback for browsers without iframes.
		outer := w.session
		if n.ContentDocument.SessionID != "" {
			w.session = n.ContentDocument.SessionID
		}
		w.writeNode(*n.ContentDocument, depth+1)
		w.session = outer
	} else {
		for _, ch := range n.Children {
			w.writeNode(ch, depth+1)
		}
	}
	for _, sr := range n.ShadowRoots {
		w.writeIndent(depth + 1)
		mode := sanitizeXMLText(sr.ShadowRootType)
		if mode == "" {
			mode = "open"
		}
		w.buf.WriteString(`<ag-shadow-root mode="`)
		_ = xml.EscapeText(w.buf, []byte(mode))
		w.buf.WriteString("\">\n")
		for _, ch := range sr.Children {
			w.writeNode(ch, depth+2)
		}
		w.writeIndent(depth + 1)
		w.buf.WriteString("</ag-shadow-root>\n")
	}
	if n.TemplateContent != nil {
		w.writeIndent(depth + 1)
		w.buf.WriteString("<ag-template-content>\n")
		w.writeNode(*n.TemplateContent, depth+2)
		w.writeIndent(depth + 1)
		w.buf.WriteString("</ag-template-content>\n")
	}
	w.writeIndent(depth)
	w.buf.WriteString("</")
	w.buf.WriteString(tag)
	w.buf.WriteString(">\n")
}

func sanitizeComment(s string) string {
	s = sanitizeXMLText(s)
	s = strings.ReplaceAll(s, "--", "-")
	s = strings.TrimRight(s, "-")
	return s
}

func sanitizeXMLText(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == utf8.RuneError {
			continue
		}
		if r == 0x9 || r == 0xA || r == 0xD || (r >= 0x20 && r <= 0xD7FF) || (r >= 0xE000 && r <= 0xFFFD) || (r >= 0x10000 && r <= 0x10FFFF) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func sanitizeXMLName(raw, fallback string) string {
	if raw == "" {
		return fallback
	}
	var b strings.Builder
	b.Grow(len(raw))
	for i, r := range raw {
		isStart := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r == '_' || r == ':'
		isChar := isStart || (r >= '0' && r <= '9') || r == '-' || r == '.'
		if i == 0 {
			if isStart {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
				if isChar {
					b.WriteRune(r)
				}
			}
			continue
		}
		if isChar {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	if b.Len() == 0 {
		return fallback
	}
	return b.String()
}

// MirrorFilePath returns the canonical read-only mirror file path for tabID inside dir.
func MirrorFilePath(dir, tabID string) string {
	safe := strings.Map(func(r rune) rune {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			return r
		}
		return '_'
	}, tabID)
	if safe == "" {
		safe = "tab"
	}
	return filepath.Join(dir, safe+".xml")
}

// WriteReadOnlyFile atomically writes data to <dir>/<tabID>.xml and sets mode 0o444 (read-only).
func WriteReadOnlyFile(dir, tabID string, data []byte) (string, error) {
	if dir == "" {
		return "", errors.New("empty dom mirror directory")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	dst := MirrorFilePath(dir, tabID)
	tmp := dst + ".tmp"
	_ = os.Chmod(tmp, 0o600)
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return "", err
	}
	_ = os.Chmod(tmp, 0o444)

	if runtime.GOOS == "windows" {
		_ = os.Chmod(dst, 0o600)
	}
	var renameErr error
	for attempt := 0; attempt < 3; attempt++ {
		if err := os.Rename(tmp, dst); err == nil {
			_ = os.Chmod(dst, 0o444)
			return dst, nil
		} else {
			renameErr = err
		}
		time.Sleep(15 * time.Millisecond)
	}
	_ = os.Remove(tmp)
	if runtime.GOOS == "windows" {
		_ = os.Chmod(dst, 0o600)
		if err := os.WriteFile(dst, data, 0o600); err == nil {
			_ = os.Chmod(dst, 0o444)
			return dst, nil
		}
	}
	return "", renameErr
}

// RemoveReadOnlyFile removes a read-only mirror file cleanly across POSIX and Windows.
func RemoveReadOnlyFile(path string) error {
	if path == "" {
		return nil
	}
	_ = os.Chmod(path, 0o600)
	err := os.Remove(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
