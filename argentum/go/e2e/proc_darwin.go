//go:build darwin

package e2e

import (
	"os/exec"
	"strconv"
	"strings"
)

func readProcessCmdline(pid int) (string, error) {
	out, err := exec.Command("ps", "-o", "args=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
