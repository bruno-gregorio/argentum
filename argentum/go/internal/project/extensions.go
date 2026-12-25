package project

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// globalExtension is an entry of the user's extensions file.
type globalExtension struct {
	Path    string `json:"path"`
	Enabled *bool  `json:"enabled"` // Defaults to true.
}

// EnabledExtensions returns the folders of the browser extensions to load: those that the user's
// extensions file turns on, after a project's overrides. Overrides can only name extensions from
// that file, so a project from someone else's repository cannot bring its own.
func EnabledExtensions(overrides map[string]bool) ([]string, error) {
	dir, err := Dir()
	if err != nil {
		if len(overrides) == 0 {
			return nil, nil
		}
		return nil, err
	}
	file, err := fileIn(dir, "extensions")
	if err != nil {
		return nil, err
	}
	var global map[string]globalExtension
	if file != "" {
		data, err := readAsJSON(file)
		if err != nil {
			return nil, err
		}
		if err := strictDecode(data, &global); err != nil {
			return nil, fmt.Errorf("%s: %w", file, err)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(overrides)) {
		if _, ok := global[name]; !ok {
			return nil, fmt.Errorf("extensions: %q is not listed in %s", name, filepath.Join(dir, "extensions.yaml"))
		}
	}

	var paths []string
	for _, name := range slices.Sorted(maps.Keys(global)) {
		ext := global[name]
		if ext.Path == "" {
			return nil, fmt.Errorf("%s: %q needs a path", file, name)
		}
		enabled, overridden := overrides[name]
		if !overridden {
			enabled = ext.Enabled == nil || *ext.Enabled
		}
		if !enabled {
			continue
		}
		path, err := expandPath(dir, ext.Path)
		if err != nil {
			return nil, err
		}
		if strings.Contains(path, ",") {
			return nil, fmt.Errorf("%s: the path of %q cannot contain a comma", file, name)
		}
		if _, err := os.Stat(filepath.Join(path, "manifest.json")); err != nil {
			return nil, fmt.Errorf("%s: %q is not an unpacked extension: %w", file, name, err)
		}
		paths = append(paths, path)
	}
	return paths, nil
}
