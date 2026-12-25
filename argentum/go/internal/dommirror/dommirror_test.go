package dommirror

import (
	"bytes"
	"encoding/xml"
	"io"
	"os"
	"strings"
	"testing"
)

func TestSerializeXMLPruningAndShadow(t *testing.T) {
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
	if strings.Contains(xmlStr, "data-ag-") {
		t.Fatalf("attributes that the page does not have:\n%s", xmlStr)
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
	doc := func(root CDPNode) *CDPNode {
		return &CDPNode{NodeType: 9, NodeName: "#document", Children: []CDPNode{root}}
	}
	inner := el("IFRAME", 7)
	inner.ContentDocument = doc(el("HTML", 8))
	outer := el("IFRAME", 2, CDPNode{NodeType: 3, NodeName: "#text", NodeValue: "fallback"})
	outer.ContentDocument = doc(el("HTML", 2, inner))
	res := SerializeXML(*doc(el("HTML", 1, outer, el("P", 3))), SerializeOptions{TabID: "t"})
	want := `<html>
  <iframe>
    <html>
      <iframe>
        <html/>
      </iframe>
    </html>
  </iframe>
  <p/>
</html>`
	if !strings.Contains(string(res.XML), want) {
		t.Errorf("got:\n%s\nwant:\n%s", res.XML, want)
	}
}
