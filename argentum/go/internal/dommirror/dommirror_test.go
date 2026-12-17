package dommirror

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"strings"
	"testing"
)

func TestSerializeXMLPruningShadowAndRefs(t *testing.T) {
	root := CDPNode{
		NodeType: 9,
		Children: []CDPNode{
			{
				NodeType:      1,
				LocalName:     "html",
				BackendNodeID: 10,
				Children: []CDPNode{
					{
						NodeType:      1,
						LocalName:     "head",
						BackendNodeID: 11,
						Children: []CDPNode{
							{NodeType: 1, LocalName: "script", BackendNodeID: 12, Children: []CDPNode{{NodeType: 3, NodeValue: "console.log(1)"}}},
							{NodeType: 1, LocalName: "style", BackendNodeID: 13, Children: []CDPNode{{NodeType: 3, NodeValue: "body{}"}}},
						},
					},
					{
						NodeType:      1,
						LocalName:     "body",
						BackendNodeID: 14,
						Children: []CDPNode{
							{NodeType: 8, NodeValue: "comment -- stripped"},
							{
								NodeType:      1,
								LocalName:     "button",
								BackendNodeID: 42,
								Attributes:    []string{"id", "go", "data-img", "data:image/png;base64," + strings.Repeat("A", 120)},
								Children:      []CDPNode{{NodeType: 3, NodeValue: "Click \x00Me"}},
							},
							{
								NodeType:      1,
								LocalName:     "my-widget",
								BackendNodeID: 55,
								ShadowRoots: []CDPNode{
									{
										NodeType:       11,
										ShadowRootType: "closed",
										Children: []CDPNode{
											{NodeType: 1, LocalName: "span", BackendNodeID: 56, Children: []CDPNode{{NodeType: 3, NodeValue: "Inside shadow"}}},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	}

	res := SerializeXML(root, SerializeOptions{
		TabID:    "tab-1",
		URL:      "https://example.com/--test",
		Revision: 3,
		Prune:    true,
	})
	xmlStr := string(res.XML)

	if !strings.Contains(xmlStr, "READ-ONLY Argentum DOM mirror") {
		t.Fatalf("missing read-only header in XML:\n%s", xmlStr)
	}
	if strings.Contains(xmlStr, "<script") || strings.Contains(xmlStr, "<style") || strings.Contains(xmlStr, "stripped") {
		t.Fatalf("expected script/style/comments to be pruned:\n%s", xmlStr)
	}
	if !strings.Contains(xmlStr, `...(pruned)`) {
		t.Fatalf("expected long data: URI attribute to be pruned:\n%s", xmlStr)
	}
	if !strings.Contains(xmlStr, `<ag-shadow-root mode="closed">`) {
		t.Fatalf("expected shadow root expansion:\n%s", xmlStr)
	}
	if !strings.Contains(xmlStr, `data-ag-ref="`) || res.Refs["d4"] != 42 {
		t.Fatalf("expected button ref d4 -> 42, got refs=%v\n%s", res.Refs, xmlStr)
	}

	dec := xml.NewDecoder(bytes.NewReader(res.XML))
	for {
		_, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("generated XML is not valid XML 1.0: %v\n%s", err, xmlStr)
		}
	}
}

func TestWriteAndRemoveReadOnlyFile(t *testing.T) {
	dir := t.TempDir()
	path, err := WriteReadOnlyFile(dir, "tab-1", []byte("<html/>\n"))
	if err != nil {
		t.Fatalf("WriteReadOnlyFile: %v", err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatalf("Stat: %v", err)
	}
	if st.Mode().Perm()&0o222 != 0 {
		t.Fatalf("expected read-only mode, got %o", st.Mode().Perm())
	}

	// Second write updates read-only file cleanly.
	if _, err := WriteReadOnlyFile(dir, "tab-1", []byte("<html><body/></html>\n")); err != nil {
		t.Fatalf("second WriteReadOnlyFile: %v", err)
	}
	b, err := os.ReadFile(path)
	if err != nil || string(b) != "<html><body/></html>\n" {
		t.Fatalf("unexpected updated content: %q (err=%v)", string(b), err)
	}

	if err := RemoveReadOnlyFile(path); err != nil {
		t.Fatalf("RemoveReadOnlyFile: %v", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("expected file to be removed, stat err=%v", err)
	}
}

func TestSerializeXML_NestsIframeContent(t *testing.T) {
	el := func(name string, id int64, children ...CDPNode) CDPNode {
		return CDPNode{NodeType: 1, NodeName: name, LocalName: strings.ToLower(name), BackendNodeID: id, Children: children}
	}
	doc := func(session string, root CDPNode) *CDPNode {
		return &CDPNode{NodeType: 9, NodeName: "#document", SessionID: session, Children: []CDPNode{root}}
	}
	inner := el("IFRAME", 7)
	inner.ContentDocument = doc("", el("HTML", 8))
	outer := el("IFRAME", 2, CDPNode{NodeType: 3, NodeName: "#text", NodeValue: "fallback"})
	outer.ContentDocument = doc("child", el("HTML", 2, inner))
	res := SerializeXML(*doc("", el("HTML", 1, outer, el("P", 3))), SerializeOptions{TabID: "t"})
	want := `<html data-ag-ref="d1">
  <iframe data-ag-ref="d2">
    <html data-ag-ref="d3">
      <iframe data-ag-ref="d4">
        <html data-ag-ref="d5"/>
      </iframe>
    </html>
  </iframe>
  <p data-ag-ref="d6"/>
</html>`
	if !strings.Contains(string(res.XML), want) {
		t.Errorf("got:\n%s\nwant:\n%s", res.XML, want)
	}
	for ref, session := range map[string]string{"d1": "", "d2": "", "d3": "child", "d4": "child", "d5": "child", "d6": ""} {
		if res.RefSessions[ref] != session {
			t.Errorf("%s has session %q, want %q", ref, res.RefSessions[ref], session)
		}
	}
}
