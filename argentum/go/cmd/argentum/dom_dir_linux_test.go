package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestMakeRAMDir(t *testing.T) {
	if dir := makeRAMDir([]string{"", "/proc", filepath.Join(t.TempDir(), "missing")}); dir != "" {
		t.Errorf("%s is not in RAM", dir)
	}
	dir := makeRAMDir([]string{"/proc", "/dev/shm"})
	if dir == "" {
		t.Skip("/dev/shm is not in RAM here")
	}
	defer os.RemoveAll(dir)
	if st, err := os.Stat(dir); err != nil || filepath.Dir(dir) != "/dev/shm" || st.Mode().Perm() != 0o700 {
		t.Errorf("%s: %v, %v", dir, st, err)
	}
}
