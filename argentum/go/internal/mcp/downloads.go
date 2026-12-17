package mcp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// Chromium only has download settings per browser profile, which agents can share. So it saves every
// download in the server's directory, named by GUID, and the server applies the owning agent's settings.

// downloadOwner returns the tab that a download in frameID belongs to. A page that a tab opened is no
// tab itself, so its downloads belong to the opener.
func (s *Server) downloadOwner(frameID string) (*session.Tab, bool) {
	for range 16 { // Openers can have openers.
		if tab, ok := s.tabOfFrame(frameID); ok {
			return tab, true
		}
		s.framesMu.Lock()
		opener, ok := s.openers[frameID]
		s.framesMu.Unlock()
		if !ok {
			break
		}
		frameID = opener
	}
	return nil, false
}

func (s *Server) trackOpener(params json.RawMessage) {
	var p struct {
		TargetInfo struct {
			TargetID string `json:"targetId"`
			OpenerID string `json:"openerId"`
		} `json:"targetInfo"`
	}
	if json.Unmarshal(params, &p) == nil && p.TargetInfo.OpenerID != "" {
		s.framesMu.Lock()
		s.openers[p.TargetInfo.TargetID] = p.TargetInfo.OpenerID
		s.framesMu.Unlock()
	}
}

func (s *Server) forgetOpener(params json.RawMessage) {
	var p struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(params, &p) == nil {
		s.framesMu.Lock()
		delete(s.openers, p.TargetID)
		s.framesMu.Unlock()
	}
}

func (s *Server) handleDownloadWillBegin(params json.RawMessage) {
	var p struct {
		FrameID           string `json:"frameId"`
		GUID              string `json:"guid"`
		URL               string `json:"url"`
		SuggestedFilename string `json:"suggestedFilename"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.GUID == "" {
		return
	}
	rec := events.DownloadRecord{
		ID:                p.GUID,
		GUID:              p.GUID,
		AgentID:           s.cfg.DefaultAgentID,
		URL:               p.URL,
		SuggestedFilename: p.SuggestedFilename,
		State:             "inProgress",
		Settings:          s.serverDownloadSettings(),
	}
	if tab, ok := s.downloadOwner(p.FrameID); ok {
		rec.AgentID, rec.SessionKey, rec.TabID = tab.AgentID, tab.SessionKey, tab.ID
		rec.BrowserContextID = tab.BrowserContextID
		rec.Settings = s.events.DownloadSettings(tab.AgentID)
	}
	if rec.Settings.Mode == events.DownloadDeny {
		rec.State = "canceled"
		rec = s.events.UpsertDownload(rec)
		go func() { _ = s.cancelDownload(context.Background(), rec) }()
		s.publishDownload(events.KindDownloadFailed, rec, map[string]any{"url": rec.URL, "reason": "denied"})
		return
	}
	if rec.Settings.Dir != "" {
		rec.SavePath = filepath.Join(rec.Settings.Dir, downloadName(rec))
	}
	rec = s.events.UpsertDownload(rec)
	s.events.Publish(events.Event{
		ID:         "dl-" + p.GUID,
		Kind:       events.KindDownloadStarted,
		AgentID:    rec.AgentID,
		SessionKey: rec.SessionKey,
		TabID:      rec.TabID,
		Data: map[string]any{
			"download_id":        rec.ID,
			"url":                rec.URL,
			"suggested_filename": rec.SuggestedFilename,
			"save_path":          rec.SavePath,
		},
	})
}

func (s *Server) handleDownloadProgress(params json.RawMessage) {
	var p struct {
		GUID          string  `json:"guid"`
		TotalBytes    float64 `json:"totalBytes"`
		ReceivedBytes float64 `json:"receivedBytes"`
		State         string  `json:"state"` // inProgress, completed, canceled
		FilePath      string  `json:"filePath"`
	}
	if err := json.Unmarshal(params, &p); err != nil || p.GUID == "" {
		return
	}
	src := p.FilePath
	if src == "" && s.cfg.DownloadDir != "" {
		src = filepath.Join(s.cfg.DownloadDir, p.GUID)
	}
	prev, _ := s.events.GetDownload(p.GUID)
	if prev.Settings.Mode == events.DownloadDeny {
		if p.State == "completed" && src != "" { // It was done before the cancel arrived.
			_ = os.Remove(src)
		}
		return
	}
	rec := events.DownloadRecord{
		ID:            p.GUID,
		GUID:          p.GUID,
		State:         p.State,
		TotalBytes:    int64(p.TotalBytes),
		ReceivedBytes: int64(p.ReceivedBytes),
	}
	switch p.State {
	case "completed":
		go s.finishDownload(rec, src) // Moving a file can take long.
	case "canceled":
		s.publishDownload(events.KindDownloadFailed, s.events.UpsertDownload(rec), nil)
	default:
		s.publishDownload(events.KindDownloadProgress, s.events.UpsertDownload(rec), nil)
	}
}

// finishDownload moves a completed download from src to where its agent wants it, then reports it.
func (s *Server) finishDownload(rec events.DownloadRecord, src string) {
	s.downloadMu.Lock() // Also keeps two downloads from taking the same free name.
	defer s.downloadMu.Unlock()
	prev, _ := s.events.GetDownload(rec.ID)
	if prev.State == "completed" {
		return
	}
	rec.SavePath = src
	extra := map[string]any{}
	if dir := prev.Settings.Dir; dir != "" && src != "" {
		dst := filepath.Join(dir, downloadName(prev))
		if dst != src {
			dst = freePath(dst)
			if err := moveFile(src, dst); err != nil {
				extra["error"] = err.Error()
			} else {
				rec.SavePath = dst
			}
		}
	}
	s.publishDownload(events.KindDownloadCompleted, s.events.UpsertDownload(rec), extra)
}

func (s *Server) publishDownload(kind events.EventKind, rec events.DownloadRecord, extra map[string]any) {
	data := map[string]any{
		"download_id":    rec.ID,
		"state":          rec.State,
		"total_bytes":    rec.TotalBytes,
		"received_bytes": rec.ReceivedBytes,
		"save_path":      rec.SavePath,
	}
	for k, v := range extra {
		data[k] = v
	}
	s.events.Publish(events.Event{Kind: kind, AgentID: rec.AgentID, SessionKey: rec.SessionKey, TabID: rec.TabID, Data: data})
}

func (s *Server) cancelDownload(ctx context.Context, rec events.DownloadRecord) error {
	if s.browser == nil {
		return nil
	}
	params := map[string]any{"guid": rec.GUID}
	if rec.BrowserContextID != "" {
		params["browserContextId"] = rec.BrowserContextID
	}
	_, err := s.browser.Send(ctx, "", "Browser.cancelDownload", params)
	return err
}

func (s *Server) serverDownloadSettings() events.DownloadSettings {
	return events.DownloadSettings{Mode: events.DownloadAllowAndName, Dir: s.cfg.DownloadDir}
}

// configureDownloads changes the settings of one agent, or with agentID "" of agents without their own.
// It returns the settings now in use.
func (s *Server) configureDownloads(agentID, mode, dir string) (events.DownloadSettings, error) {
	if mode == "default" {
		if dir != "" {
			return events.DownloadSettings{}, errors.New("mode=default takes no dir")
		}
		if agentID == "" {
			s.events.SetDownloadSettings("", s.serverDownloadSettings())
		} else {
			s.events.ResetDownloadSettings(agentID)
		}
		return s.events.DownloadSettings(agentID), nil
	}
	next := s.events.DownloadSettings(agentID)
	switch next.Mode = events.DownloadMode(mode); next.Mode {
	case "":
		next.Mode = events.DownloadAllowAndName
	case events.DownloadAllow, events.DownloadAllowAndName, events.DownloadDeny:
	default:
		return next, fmt.Errorf("unsupported download mode %q (expected allow, allowAndName, deny, or default)", mode)
	}
	if dir != "" {
		abs, err := filepath.Abs(dir)
		if err != nil {
			return next, err
		}
		if err := os.MkdirAll(abs, 0o755); err != nil {
			return next, err
		}
		next.Dir = abs
	}
	s.events.SetDownloadSettings(agentID, next)
	return next, nil
}

// downloadName is the file name that the download's settings ask for.
func downloadName(rec events.DownloadRecord) string {
	// The page chooses the suggested name, so it must not lead out of the directory.
	name := filepath.Base(rec.SuggestedFilename)
	if rec.Settings.Mode != events.DownloadAllow || name == "." || name == ".." || name == string(filepath.Separator) {
		return rec.GUID
	}
	return name
}

// freePath returns path, or "name (1).ext" and so on if it is taken.
func freePath(path string) string {
	ext := filepath.Ext(path)
	stem := strings.TrimSuffix(path, ext)
	for i := 1; ; i++ {
		if _, err := os.Lstat(path); err != nil {
			return path
		}
		path = fmt.Sprintf("%s (%d)%s", stem, i, ext)
	}
}

// moveFile renames src to dst, or copies it if they are on different file systems.
func moveFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if os.Rename(src, dst) == nil {
		return nil
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if err = errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(dst)
		return err
	}
	return os.Remove(src)
}
