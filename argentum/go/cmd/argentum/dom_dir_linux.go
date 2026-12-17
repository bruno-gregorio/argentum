package main

import (
	"os"
	"syscall"
)

// ramDirs are the folders Linux may keep in RAM, the one private to the user first.
func ramDirs() []string {
	return []string{os.Getenv("XDG_RUNTIME_DIR"), "/dev/shm"}
}

// makeRAMDir creates a folder in RAM that only the user can read, or returns "" if it cannot.
func makeRAMDir(parents []string) string {
	for _, parent := range parents {
		var fs syscall.Statfs_t
		if parent == "" || syscall.Statfs(parent, &fs) != nil {
			continue
		}
		if kind := uint32(fs.Type); kind != 0x01021994 && kind != 0x858458f6 { // tmpfs and ramfs
			continue
		}
		if dir, err := os.MkdirTemp(parent, "argentum-mcp-dom-*"); err == nil {
			return dir
		}
	}
	return ""
}
