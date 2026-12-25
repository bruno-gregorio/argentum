package project

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

var fileTypes = []string{".json", ".yaml", ".yml"}

// Dir holds the browser data, in one folder per project name. Projects with the same name share it.
func Dir() (string, error) {
	base, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(base, "argentum-projects"), nil
}

// Load reads the config at path, which may also be the folder that holds it.
func Load(path string) (*Config, error) {
	if path == "" {
		return nil, errors.New("--config needs a file")
	}
	path, err := canonical(path)
	if err != nil {
		return nil, err
	}
	if st, err := os.Stat(path); err == nil && st.IsDir() {
		file, err := fileIn(path, "argentum")
		if err != nil {
			return nil, err
		}
		if file == "" {
			return nil, fmt.Errorf("no argentum.json or argentum.yaml in %s", path)
		}
		path = file
	}
	return Parse(path)
}

// Discover looks for argentum.json or argentum.yaml in dir and, inside a Git repository, in its
// parents up to the repository root. It returns nil when there is none.
//
// Such a file may have arrived with someone else's repository, so it cannot choose another data
// folder or pass raw Chromium flags.
func Discover(dir string) (*Config, error) {
	dir, err := canonical(dir)
	if err != nil {
		return nil, err
	}
	dirs := []string{dir}
	for d := dir; ; d = filepath.Dir(d) {
		if d != dir {
			dirs = append(dirs, d)
		}
		if _, err := os.Stat(filepath.Join(d, ".git")); err == nil {
			break
		}
		if filepath.Dir(d) == d {
			dirs = dirs[:1]
			break
		}
	}
	for _, d := range dirs {
		file, err := fileIn(d, "argentum")
		if err != nil {
			return nil, err
		}
		if file == "" {
			continue
		}
		c, err := Parse(file)
		if err != nil {
			return nil, err
		}
		c.Discovered = true
		defaultDir, err := Dir()
		if err != nil {
			return nil, err
		}
		if len(c.Flags) > 0 || c.UserDataDir != filepath.Join(defaultDir, c.Name) {
			return nil, fmt.Errorf("%s sets flags or userDataDir, which is only allowed when you ask for it: --config=%s", file, file)
		}
		return c, nil
	}
	return nil, nil
}

// fileIn returns the file called name in dir, whichever its type, or "" if there is none.
func fileIn(dir, name string) (string, error) {
	var found []string
	for _, ext := range fileTypes {
		file := filepath.Join(dir, name+ext)
		if st, err := os.Stat(file); err == nil && !st.IsDir() {
			found = append(found, file)
		}
	}
	switch len(found) {
	case 0:
		return "", nil
	case 1:
		return found[0], nil
	}
	return "", fmt.Errorf("keep only one of %s", strings.Join(found, ", "))
}

func canonical(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(abs)
}
