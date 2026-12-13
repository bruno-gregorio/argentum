package mcp

import (
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"
)

const (
	// DefaultMCPPort is 10787 (derived from silver's atomic mass 107.87 — Argentum).
	DefaultMCPPort = 10787
	// DefaultMCPMaxPorts bounds sequential port probing when the desired port is busy.
	DefaultMCPMaxPorts = 9
	// DiscoveryFileName is written inside <user-data-dir> while the MCP sidecar is listening.
	DiscoveryFileName = "argentum-mcp.json"
)

// DiscoveryInfo records the active MCP sidecar endpoint for a browser user-data-dir.
type DiscoveryInfo struct {
	PID           int       `json:"pid"`
	BrowserPID    int       `json:"browser_pid,omitempty"`
	Port          int       `json:"port"`
	MCPURL        string    `json:"mcp_url"`
	BaseURL       string    `json:"base_url"`
	ControlSocket string    `json:"control_socket,omitempty"`
	StartedAt     time.Time `json:"started_at"`
}

// BindMCPPort binds 127.0.0.1:<startPort>, scanning up to maxPorts consecutive ports if occupied.
// When startPort == 0, an OS-assigned ephemeral port is used.
func BindMCPPort(startPort, maxPorts int) (net.Listener, int, error) {
	if startPort < 0 || startPort > 65535 {
		return nil, 0, fmt.Errorf("invalid mcp port %d", startPort)
	}
	if startPort == 0 {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			return nil, 0, fmt.Errorf("bind ephemeral mcp port: %w", err)
		}
		return ln, ln.Addr().(*net.TCPAddr).Port, nil
	}
	if maxPorts <= 0 {
		maxPorts = DefaultMCPMaxPorts
	}

	var lastErr error
	for offset := 0; offset < maxPorts; offset++ {
		candidate := startPort + offset
		if candidate > 65535 {
			break
		}
		ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", candidate))
		if err == nil {
			return ln, candidate, nil
		}
		lastErr = err
	}
	return nil, 0, fmt.Errorf("failed to bind MCP port in range %d..%d (tried %d ports): %w",
		startPort, min(65535, startPort+maxPorts-1), maxPorts, lastErr)
}

// DiscoveryPath returns the path to argentum-mcp.json inside userDataDir.
func DiscoveryPath(userDataDir string) string {
	if userDataDir == "" {
		return ""
	}
	return filepath.Join(userDataDir, DiscoveryFileName)
}

// WriteDiscoveryFile atomically writes DiscoveryInfo into userDataDir/argentum-mcp.json.
func WriteDiscoveryFile(userDataDir string, info DiscoveryInfo) error {
	p := DiscoveryPath(userDataDir)
	if p == "" {
		return errors.New("empty userDataDir")
	}
	if err := os.MkdirAll(userDataDir, 0o755); err != nil {
		return err
	}
	b, err := json.MarshalIndent(info, "", "  ")
	if err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}

// ReadDiscoveryFile loads DiscoveryInfo from userDataDir/argentum-mcp.json.
func ReadDiscoveryFile(userDataDir string) (DiscoveryInfo, error) {
	p := DiscoveryPath(userDataDir)
	if p == "" {
		return DiscoveryInfo{}, errors.New("empty userDataDir")
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return DiscoveryInfo{}, err
	}
	var info DiscoveryInfo
	if err := json.Unmarshal(b, &info); err != nil {
		return DiscoveryInfo{}, err
	}
	return info, nil
}

// RemoveDiscoveryFile removes userDataDir/argentum-mcp.json if present.
func RemoveDiscoveryFile(userDataDir string) {
	p := DiscoveryPath(userDataDir)
	if p != "" {
		_ = os.Remove(p)
	}
}
