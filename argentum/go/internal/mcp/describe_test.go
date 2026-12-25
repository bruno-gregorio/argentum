package mcp

import (
	"encoding/json"
	"regexp"
	"strings"
	"testing"
)

// Agents learn the browser from these texts, so every tool and parameter needs one.
func TestToolsAreDescribed(t *testing.T) {
	s := NewServer(ServerConfig{DOMMirrorDir: t.TempDir(), DownloadDir: t.TempDir()})
	defer s.Close()

	known := map[string]bool{"pending_events": true, "covered_by": true, "text_truncated": true, "file_path": true, "argentum_config_set": true, "auth_required": true, "scale_x": true, "scale_y": true, "max_width": true}
	used := map[string]bool{}
	var texts []string

	var check func(path string, prop map[string]any)
	check = func(path string, prop map[string]any) {
		desc, _ := prop["description"].(string)
		if desc == "" {
			t.Errorf("%s has no description", path)
		}
		texts = append(texts, desc)
		if prop["type"] == "array" && prop["items"] == nil {
			t.Errorf("%s does not say what the array holds", path)
		}
		inside := prop
		if items, ok := prop["items"].(map[string]any); ok {
			inside = items
		}
		props, _ := inside["properties"].(map[string]any)
		if inside["type"] == "object" && len(props) == 0 {
			t.Errorf("%s does not say what the object holds", path)
		}
		for name, p := range props {
			known[name] = true
			check(path+"."+name, p.(map[string]any))
		}
	}
	for _, te := range s.tools {
		known[te.Def.Name] = true
		if te.Def.Description == "" {
			t.Errorf("%s has no description", te.Def.Name)
		}
		texts = append(texts, te.Def.Description)
		for name, p := range te.Def.InputSchema["properties"].(map[string]any) {
			known[name], used[name], used[te.Def.Name+"."+name] = true, true, true
			check(te.Def.Name+"."+name, p.(map[string]any))
		}
	}
	for key := range paramDocs {
		if !used[key] {
			t.Errorf("paramDocs describes %q, which no tool has", key)
		}
	}
	for key := range paramSchemas {
		if !used[key] {
			t.Errorf("paramSchemas has %q, which no tool has", key)
		}
	}

	// Names in the texts must exist.
	resp := s.handleRequest(t.Context(), &mcpSession{}, RPCRequest{Method: "initialize"})
	raw, err := json.Marshal(resp.Result)
	if err != nil {
		t.Fatal(err)
	}
	var init struct {
		Instructions string `json:"instructions"`
	}
	if err := json.Unmarshal(raw, &init); err != nil || init.Instructions == "" {
		t.Fatalf("initialize has no instructions: %v", err)
	}
	for _, name := range []string{"key_press", "key_down", "mouse_click", "mouse_move"} {
		known[name] = true
	}
	for _, name := range regexp.MustCompile(`\b[a-z]+(_[a-z]+)+\b`).FindAllString(strings.Join(append(texts, init.Instructions), "\n"), -1) {
		if !known[name] && name != "pause_and_notify" && name != "auto_accept" && name != "auto_dismiss" && name != "save_as" {
			t.Errorf("a text mentions %q, which does not exist", name)
		}
	}
}
