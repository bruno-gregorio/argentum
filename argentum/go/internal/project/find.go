package project

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ownerFile, inside a project's data, records which file the logins belong to.
const ownerFile = "argentum-project.json"

var extensions = []string{".json", ".yaml", ".yml"}

type owner struct {
	Config string `json:"config"`
}

// Dir holds each project's browser data, in a folder with the project's name.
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
		file, err := fileIn(path)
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
		file, err := fileIn(d)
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

// Claim ties the project's logins to its file, so that another file with the same name cannot use
// them by accident or on purpose.
func (c *Config) Claim() error {
	if err := os.MkdirAll(c.UserDataDir, 0o700); err != nil {
		return err
	}
	current := ownerOf(c.UserDataDir)
	if current == c.Path {
		return nil
	}
	if current != "" {
		if nameOf(current) == c.Name {
			return fmt.Errorf("project name %q is already used by %s; choose another name in %s", c.Name, current, c.Path)
		}
		if c.Discovered {
			return fmt.Errorf("project %q belonged to %s; if you moved it, run once with --config=%s", c.Name, current, c.Path)
		}
	}
	data, err := json.Marshal(owner{Config: c.Path})
	if err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(c.UserDataDir, ownerFile), append(data, '\n'), 0o600)
}

func ownerOf(userDataDir string) string {
	var o owner
	data, err := os.ReadFile(filepath.Join(userDataDir, ownerFile))
	if err != nil || json.Unmarshal(data, &o) != nil {
		return ""
	}
	return o.Config
}

// nameOf returns the name set in a config file, or "" if it cannot be read.
func nameOf(path string) string {
	var c struct {
		Name string `json:"name"`
	}
	data, err := readAsJSON(path)
	if err != nil || json.Unmarshal(data, &c) != nil {
		return ""
	}
	return c.Name
}

func fileIn(dir string) (string, error) {
	var found []string
	for _, ext := range extensions {
		file := filepath.Join(dir, "argentum"+ext)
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
