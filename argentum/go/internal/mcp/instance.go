package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"time"
)

// LiveInstance returns the Argentum running on userDataDir. The discovery file alone is not proof:
// after a crash it can name a port that now belongs to another profile's instance.
func LiveInstance(ctx context.Context, userDataDir string) (DiscoveryInfo, bool) {
	info, err := ReadDiscoveryFile(userDataDir)
	if err != nil || info.Port <= 0 {
		return DiscoveryInfo{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf("http://127.0.0.1:%d/healthz", info.Port), nil)
	if err != nil {
		return DiscoveryInfo{}, false
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return DiscoveryInfo{}, false
	}
	defer func() { _ = resp.Body.Close() }()
	var health struct {
		Server string `json:"server"`
		PID    int    `json:"pid"`
	}
	if json.NewDecoder(resp.Body).Decode(&health) != nil || health.Server != "argentum-mcp" || health.PID != info.PID {
		return DiscoveryInfo{}, false
	}
	return info, true
}
