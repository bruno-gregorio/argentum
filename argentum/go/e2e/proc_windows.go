//go:build windows

package e2e

import (
	"fmt"
	"os/exec"
	"strings"
)

func readProcessCmdline(pid int) (string, error) {
	ps := fmt.Sprintf("(Get-CimInstance Win32_Process -Filter 'ProcessId=%d').CommandLine", pid)
	out, err := exec.Command("powershell", "-NoProfile", "-Command", ps).Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}
