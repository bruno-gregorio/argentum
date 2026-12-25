package events

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Policy controls how interactive browser prompts/transfers are handled automatically.
type Policy string

const (
	PolicyPauseAndNotify Policy = "pause_and_notify"
	PolicyAutoAccept     Policy = "auto_accept"
	PolicyAutoDismiss    Policy = "auto_dismiss"
	PolicyAutoSaveToDir  Policy = "auto_save_to_dir"
)

// EventKind identifies the type of browser/MCP event.
type EventKind string

const (
	KindDialogOpened      EventKind = "dialog.opened"
	KindFileChooserOpened EventKind = "file_chooser.opened"
	KindDownloadStarted   EventKind = "download.started"
	KindDownloadProgress  EventKind = "download.progress"
	KindDownloadCompleted EventKind = "download.completed"
	KindDownloadFailed    EventKind = "download.failed"
	KindPermissionRequest EventKind = "permission.requested"
	KindAuthRequired      EventKind = "auth.required"
	KindTabAudioChanged   EventKind = "tab.audio_changed"
	KindAudioActivity     EventKind = "audio.activity"
)

// Event represents an emitted browser event scoped to an agent/session/tab.
type Event struct {
	ID         string         `json:"id"`
	Kind       EventKind      `json:"kind"`
	AgentID    string         `json:"agent_id"`
	SessionKey string         `json:"session_key,omitempty"`
	TabID      string         `json:"tab_id,omitempty"`
	Pending    bool           `json:"pending"`
	Resolved   bool           `json:"resolved,omitempty"`
	Timestamp  time.Time      `json:"timestamp"`
	Data       map[string]any `json:"data,omitempty"`
}

// DownloadRecord tracks the lifecycle of an intercepted browser download.
type DownloadRecord struct {
	ID                string    `json:"id"`
	GUID              string    `json:"guid"`
	AgentID           string    `json:"agent_id"`
	SessionKey        string    `json:"session_key,omitempty"`
	TabID             string    `json:"tab_id,omitempty"`
	URL               string    `json:"url"`
	SuggestedFilename string    `json:"suggested_filename"`
	SavePath          string    `json:"save_path,omitempty"`
	State             string    `json:"state"` // inProgress, completed, canceled, failed
	TotalBytes        int64     `json:"total_bytes"`
	ReceivedBytes     int64     `json:"received_bytes"`
	UpdatedAt         time.Time `json:"updated_at"`

	BrowserContextID string           `json:"-"`
	Settings         DownloadSettings `json:"-"` // As they were when the download began.
}

// DownloadMode says what to do with an agent's downloads.
type DownloadMode string

const (
	DownloadAllow        DownloadMode = "allow"        // Save with the suggested file name.
	DownloadAllowAndName DownloadMode = "allowAndName" // Save with the download ID as the file name.
	DownloadDeny         DownloadMode = "deny"
)

// DownloadSettings are an agent's download mode and directory.
type DownloadSettings struct {
	Mode DownloadMode `json:"mode"`
	Dir  string       `json:"dir"`
}

// PolicyConfig stores per-category handling policies.
type PolicyConfig struct {
	Dialog      Policy `json:"dialog"`
	FileChooser Policy `json:"file_chooser"`
	Download    Policy `json:"download"`
	DownloadDir string `json:"download_dir,omitempty"`
	Permission  Policy `json:"permission"`
	Auth        Policy `json:"auth"`
}

// DefaultPolicyConfig returns safe defaults (pause and notify the agent).
func DefaultPolicyConfig() PolicyConfig {
	return PolicyConfig{
		Dialog:      PolicyPauseAndNotify,
		FileChooser: PolicyPauseAndNotify,
		Download:    PolicyAutoSaveToDir,
		Permission:  PolicyPauseAndNotify,
		Auth:        PolicyPauseAndNotify,
	}
}

type subscriber struct {
	id         int64
	agentID    string
	sessionKey string
	ch         chan Event
}

// Broker routes scoped events to subscribers and tracks unresolved pending prompts/downloads.
type Broker struct {
	mu       sync.RWMutex
	nextID   atomic.Int64
	policies PolicyConfig
	dialogs  map[string]Policy // agentID -> its own dialog policy

	downloadSettings map[string]DownloadSettings // agentID -> its own settings, "" -> the default

	pending   map[string]*Event          // eventID -> pending Event
	downloads map[string]*DownloadRecord // download GUID/ID -> record
	subs      map[int64]*subscriber
	history   []Event
}

// NewBroker creates an event broker with default policies.
func NewBroker(cfg PolicyConfig) *Broker {
	if cfg.Dialog == "" {
		cfg.Dialog = PolicyPauseAndNotify
	}
	if cfg.FileChooser == "" {
		cfg.FileChooser = PolicyPauseAndNotify
	}
	if cfg.Download == "" {
		cfg.Download = PolicyAutoSaveToDir
	}
	if cfg.Permission == "" {
		cfg.Permission = PolicyPauseAndNotify
	}
	if cfg.Auth == "" {
		cfg.Auth = PolicyPauseAndNotify
	}
	return &Broker{
		policies:         cfg,
		dialogs:          make(map[string]Policy),
		downloadSettings: map[string]DownloadSettings{"": {Mode: DownloadAllowAndName, Dir: cfg.DownloadDir}},
		pending:          make(map[string]*Event),
		downloads:        make(map[string]*DownloadRecord),
		subs:             make(map[int64]*subscriber),
	}
}

// Policies returns a snapshot of the current policy config.
func (b *Broker) Policies() PolicyConfig {
	b.mu.RLock()
	defer b.mu.RUnlock()
	return b.policies
}

// SetPolicies updates the broker's policy config.
func (b *Broker) SetPolicies(fn func(*PolicyConfig)) PolicyConfig {
	b.mu.Lock()
	defer b.mu.Unlock()
	if fn != nil {
		fn(&b.policies)
	}
	return b.policies
}

// SetDialogPolicy sets the dialog policy for one agent's tabs.
func (b *Broker) SetDialogPolicy(agentID string, p Policy) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.dialogs[agentID] = p
}

// DialogPolicy returns agentID's own dialog policy, or the default.
func (b *Broker) DialogPolicy(agentID string) Policy {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if p, ok := b.dialogs[agentID]; ok {
		return p
	}
	return b.policies.Dialog
}

// SetDownloadSettings sets the download settings of one agent, or with agentID "" the default.
func (b *Broker) SetDownloadSettings(agentID string, ds DownloadSettings) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.downloadSettings[agentID] = ds
}

// ResetDownloadSettings makes agentID use the default download settings again.
func (b *Broker) ResetDownloadSettings(agentID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	delete(b.downloadSettings, agentID)
}

// DownloadSettings returns agentID's own download settings, or the default.
func (b *Broker) DownloadSettings(agentID string) DownloadSettings {
	b.mu.RLock()
	defer b.mu.RUnlock()
	if ds, ok := b.downloadSettings[agentID]; ok {
		return ds
	}
	return b.downloadSettings[""]
}

// Subscribe registers a non-blocking buffered channel for events matching agentID (and optional sessionKey).
// Passing agentID == "*" receives events across all scopes (admin/observer mode).
func (b *Broker) Subscribe(agentID, sessionKey string, bufSize int) (<-chan Event, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	id := b.nextID.Add(1)
	sub := &subscriber{
		id:         id,
		agentID:    agentID,
		sessionKey: sessionKey,
		ch:         make(chan Event, bufSize),
	}
	b.mu.Lock()
	b.subs[id] = sub
	b.mu.Unlock()

	return sub.ch, func() {
		b.mu.Lock()
		if s, ok := b.subs[id]; ok {
			delete(b.subs, id)
			close(s.ch)
		}
		b.mu.Unlock()
	}
}

// Publish records an event (retaining it in Pending if pending == true) and fans out to matching subscribers.
func (b *Broker) Publish(ev Event) Event {
	if ev.ID == "" {
		ev.ID = fmt.Sprintf("ev-%d", b.nextID.Add(1))
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now().UTC()
	}

	b.mu.Lock()
	if ev.Pending {
		cp := ev
		b.pending[ev.ID] = &cp
	}
	b.history = append(b.history, ev)
	if len(b.history) > 512 {
		b.history = b.history[len(b.history)-512:]
	}
	targets := make([]*subscriber, 0, len(b.subs))
	for _, s := range b.subs {
		if scopeMatches(s.agentID, s.sessionKey, ev.AgentID, ev.SessionKey) {
			targets = append(targets, s)
		}
	}
	b.mu.Unlock()

	for _, s := range targets {
		select {
		case s.ch <- ev:
		default:
		}
	}
	return ev
}

// Resolve marks a pending event as resolved and removes it from the pending map.
func (b *Broker) Resolve(eventID string) (Event, bool) {
	b.mu.Lock()
	defer b.mu.Unlock()
	ev, ok := b.pending[eventID]
	if !ok {
		return Event{}, false
	}
	delete(b.pending, eventID)
	out := *ev
	out.Pending = false
	out.Resolved = true
	return out, true
}

// PendingByID returns a pending event without resolving it.
func (b *Broker) PendingByID(eventID string) (Event, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	ev, ok := b.pending[eventID]
	if !ok {
		return Event{}, false
	}
	return *ev, true
}

// LatestPending returns the newest pending event matching kind/tabID/agentID.
func (b *Broker) LatestPending(agentID, tabID string, kind EventKind) (Event, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	var latest *Event
	for _, ev := range b.pending {
		if agentID != "" && agentID != "*" && ev.AgentID != agentID {
			continue
		}
		if tabID != "" && ev.TabID != tabID {
			continue
		}
		if kind != "" && ev.Kind != kind {
			continue
		}
		if latest == nil || ev.Timestamp.After(latest.Timestamp) {
			latest = ev
		}
	}
	if latest == nil {
		return Event{}, false
	}
	return *latest, true
}

// Pending returns all unresolved events visible to agentID (and optional sessionKey).
func (b *Broker) Pending(agentID, sessionKey string) []Event {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]Event, 0, len(b.pending))
	for _, ev := range b.pending {
		if scopeMatches(agentID, sessionKey, ev.AgentID, ev.SessionKey) {
			out = append(out, *ev)
		}
	}
	return out
}

// PendingForTab removes and returns all pending events for a closed tab.
func (b *Broker) ClearTab(tabID string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	for id, ev := range b.pending {
		if ev.TabID == tabID {
			delete(b.pending, id)
		}
	}
}

// UpsertDownload updates or inserts a download record and returns a copy.
func (b *Broker) UpsertDownload(rec DownloadRecord) DownloadRecord {
	b.mu.Lock()
	defer b.mu.Unlock()
	if rec.ID == "" {
		rec.ID = rec.GUID
	}
	if rec.UpdatedAt.IsZero() {
		rec.UpdatedAt = time.Now().UTC()
	}
	if existing, ok := b.downloads[rec.ID]; ok {
		if rec.URL == "" {
			rec.URL = existing.URL
		}
		if rec.SuggestedFilename == "" {
			rec.SuggestedFilename = existing.SuggestedFilename
		}
		if rec.SavePath == "" {
			rec.SavePath = existing.SavePath
		}
		if rec.AgentID == "" {
			rec.AgentID = existing.AgentID
		}
		if rec.SessionKey == "" {
			rec.SessionKey = existing.SessionKey
		}
		if rec.TabID == "" {
			rec.TabID = existing.TabID
		}
		if rec.TotalBytes == 0 {
			rec.TotalBytes = existing.TotalBytes
		}
		if rec.BrowserContextID == "" {
			rec.BrowserContextID = existing.BrowserContextID
		}
		if rec.Settings == (DownloadSettings{}) {
			rec.Settings = existing.Settings
		}
	}
	cp := rec
	b.downloads[rec.ID] = &cp
	return cp
}

// GetDownload returns a download record by ID/GUID.
func (b *Broker) GetDownload(id string) (DownloadRecord, bool) {
	b.mu.RLock()
	defer b.mu.RUnlock()
	rec, ok := b.downloads[id]
	if !ok {
		return DownloadRecord{}, false
	}
	return *rec, true
}

// ListDownloads lists downloads visible to agentID (or all if "*").
func (b *Broker) ListDownloads(agentID string) []DownloadRecord {
	b.mu.RLock()
	defer b.mu.RUnlock()
	out := make([]DownloadRecord, 0, len(b.downloads))
	for _, rec := range b.downloads {
		if agentID == "" || agentID == "*" || rec.AgentID == agentID {
			out = append(out, *rec)
		}
	}
	return out
}

// ValidateSavePaths is ValidateUploadPaths for files that may not exist yet: their directory must.
func ValidateSavePaths(allowDirs, paths []string) ([]string, error) {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		name := filepath.Base(p)
		if strings.TrimSpace(p) == "" || name == "." || name == ".." || name == string(filepath.Separator) {
			return nil, fmt.Errorf("invalid save path %q", p)
		}
		if _, err := os.Lstat(p); err == nil {
			// Resolve an existing file itself, so a symlink cannot lead outside allowDirs.
			resolved, err := ValidateUploadPaths(allowDirs, []string{p})
			if err != nil {
				return nil, err
			}
			out = append(out, resolved[0])
			continue
		}
		dir, err := ValidateUploadPaths(allowDirs, []string{filepath.Dir(p)})
		if err != nil {
			return nil, err
		}
		out = append(out, filepath.Join(dir[0], name))
	}
	if len(out) == 0 {
		return nil, errors.New("at least one file path is required")
	}
	return out, nil
}

// ValidateUploadPaths ensures all candidate file paths exist inside at least one allowed directory
// when allowDirs is non-empty, resolving symlinks to prevent traversal bypasses.
func ValidateUploadPaths(allowDirs, paths []string) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("at least one file path is required")
	}

	resolvedRoots := make([]string, 0, len(allowDirs))
	for _, root := range allowDirs {
		if strings.TrimSpace(root) == "" {
			continue
		}
		abs, err := filepath.Abs(root)
		if err != nil {
			return nil, fmt.Errorf("invalid allow-upload-dir %q: %w", root, err)
		}
		if realRoot, err := filepath.EvalSymlinks(abs); err == nil {
			abs = realRoot
		}
		resolvedRoots = append(resolvedRoots, filepath.Clean(abs))
	}

	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if strings.TrimSpace(p) == "" {
			return nil, errors.New("empty file path")
		}
		abs, err := filepath.Abs(p)
		if err != nil {
			return nil, fmt.Errorf("invalid upload path %q: %w", p, err)
		}
		realPath, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, fmt.Errorf("resolve upload path %q: %w", p, err)
		}
		realPath = filepath.Clean(realPath)

		if len(resolvedRoots) > 0 {
			allowed := false
			for _, root := range resolvedRoots {
				rel, err := filepath.Rel(root, realPath)
				if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
					allowed = true
					break
				}
			}
			if !allowed {
				return nil, fmt.Errorf("upload path %q is outside allowed upload directories", p)
			}
		}
		out = append(out, realPath)
	}
	return out, nil
}

func scopeMatches(subAgent, subSession, evAgent, evSession string) bool {
	if subAgent == "*" || subAgent == "" {
		return true
	}
	if subAgent != evAgent {
		return false
	}
	if subSession != "" && evSession != "" && subSession != evSession {
		return false
	}
	return true
}
