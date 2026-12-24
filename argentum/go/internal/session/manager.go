package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/control"
)

var (
	ErrTabNotFound     = errors.New("tab not found")
	ErrAccessDenied    = errors.New("tab belongs to another agent")
	ErrTabLocked       = errors.New("tab is locked by another agent")
	ErrQuotaExceeded   = errors.New("session or tab quota exceeded")
	ErrSessionNotFound = errors.New("session not found")
)

// Quotas configures limits to keep Branch 4 always-foreground tabs bounded.
type Quotas struct {
	MaxSessions     int
	MaxTabsPerAgent int
	MaxTotalTabs    int
}

// DefaultQuotas returns sensible concurrency guardrails.
func DefaultQuotas() Quotas {
	return Quotas{
		MaxSessions:     32,
		MaxTabsPerAgent: 16,
		MaxTotalTabs:    64,
	}
}

// AgentContext isolates cookies/storage via a CDP BrowserContext per agent_id,
// or shares the browser's default context/window when Isolated is false.
type AgentContext struct {
	AgentID          string    `json:"agent_id"`
	BrowserContextID string    `json:"browser_context_id,omitempty"`
	Isolated         bool      `json:"isolated"`
	Proxy            string    `json:"proxy,omitempty"`
	CreatedAt        time.Time `json:"created_at"`
}

// TaskSession represents a (agent_id, session_key) task group mapped to a Chromium Tab Group.
type TaskSession struct {
	AgentID    string    `json:"agent_id"`
	SessionKey string    `json:"session_key"`
	GroupColor string    `json:"group_color"`
	CreatedAt  time.Time `json:"created_at"`
}

// Tab represents an individual browser tab owned by an agent and task session.
type Tab struct {
	ID               string    `json:"tab_id"`
	TargetID         string    `json:"target_id"`
	SessionID        string    `json:"cdp_session_id"`
	BrowserContextID string    `json:"browser_context_id,omitempty"`
	WindowID         int       `json:"window_id,omitempty"`
	AgentID          string    `json:"agent_id"`
	SessionKey       string    `json:"session_key"`
	URL              string    `json:"url"`
	Title            string    `json:"title"`
	Muted            bool      `json:"muted"`
	Audible          bool      `json:"audible"`
	LockedBy         string    `json:"locked_by,omitempty"`
	LockExpiresAt    time.Time `json:"lock_expires_at,omitempty"`
	CreatedAt        time.Time `json:"created_at"`

	opMu sync.Mutex
}

// ExportedState stores portable cookies and localStorage for session_export_state/session_import_state.
type ExportedState struct {
	AgentID      string            `json:"agent_id"`
	Cookies      json.RawMessage   `json:"cookies"`
	LocalStorage map[string]string `json:"local_storage,omitempty"`
	ExportedAt   time.Time         `json:"exported_at"`
}

var tabGroupColors = []string{"blue", "cyan", "green", "yellow", "orange", "pink", "purple", "red"}

// Manager tracks isolated AgentContexts, TaskSessions (Tab Groups), Tabs, locks, and quotas.
type Manager struct {
	browser *cdp.Browser
	ctrl    *control.Client
	quotas  Quotas

	mu                  sync.RWMutex
	nextID              atomic.Int64
	defaultSharedWindow bool
	sharedContextOwner  string
	downloadBehavior    string
	downloadDir         string
	agents              map[string]*AgentContext // agentID -> AgentContext
	sessions            map[string]*TaskSession  // agentID+"\x00"+sessionKey -> TaskSession
	tabs                map[string]*Tab          // tabID -> Tab
	byTarget            map[string]string        // targetID -> tabID
	byCDP               map[string]string        // cdpSessionID -> tabID
}

// NewManager creates a multi-agent session manager bound to browser (which may be nil in pure-Go unit tests).
func NewManager(browser *cdp.Browser, ctrl *control.Client, quotas Quotas) *Manager {
	if quotas.MaxSessions <= 0 {
		quotas.MaxSessions = DefaultQuotas().MaxSessions
	}
	if quotas.MaxTabsPerAgent <= 0 {
		quotas.MaxTabsPerAgent = DefaultQuotas().MaxTabsPerAgent
	}
	if quotas.MaxTotalTabs <= 0 {
		quotas.MaxTotalTabs = DefaultQuotas().MaxTotalTabs
	}
	return &Manager{
		browser:             browser,
		ctrl:                ctrl,
		quotas:              quotas,
		defaultSharedWindow: true,
		agents:              make(map[string]*AgentContext),
		sessions:            make(map[string]*TaskSession),
		tabs:                make(map[string]*Tab),
		byTarget:            make(map[string]string),
		byCDP:               make(map[string]string),
	}
}

// SetDefaultSharedWindow controls whether the primary agent reuses the main browser window
// by default (true) or forces every agent into an isolated BrowserContext window (false).
func (m *Manager) SetDefaultSharedWindow(shared bool) {
	m.mu.Lock()
	m.defaultSharedWindow = shared
	m.mu.Unlock()
}

func sessionMapKey(agentID, sessionKey string) string {
	return agentID + "\x00" + sessionKey
}

// EnsureSession creates or returns an AgentContext for agentID and a TaskSession for sessionKey.
func (m *Manager) EnsureSession(ctx context.Context, agentID, sessionKey, proxy string) (*AgentContext, *TaskSession, error) {
	return m.EnsureSessionWithIsolation(ctx, agentID, sessionKey, proxy, nil)
}

// EnsureSessionWithIsolation creates or returns an AgentContext (optionally overriding isolation)
// and a TaskSession for sessionKey.
func (m *Manager) EnsureSessionWithIsolation(ctx context.Context, agentID, sessionKey, proxy string, isolated *bool) (*AgentContext, *TaskSession, error) {
	if agentID == "" {
		agentID = "default"
	}
	if sessionKey == "" {
		sessionKey = "default"
	}

	m.mu.Lock()
	ac, agentExists := m.agents[agentID]
	sKey := sessionMapKey(agentID, sessionKey)
	ts, sessExists := m.sessions[sKey]
	if !sessExists && len(m.sessions) >= m.quotas.MaxSessions {
		m.mu.Unlock()
		return nil, nil, fmt.Errorf("%w: max sessions (%d) reached", ErrQuotaExceeded, m.quotas.MaxSessions)
	}
	if proxy != "" {
		var err error
		if agentExists && ac.Proxy != proxy {
			err = fmt.Errorf("agent %q already has a browser context, so its proxy cannot change; use another agent_id, or close its session first", agentID)
		} else if isolated != nil && !*isolated {
			err = errors.New("a proxy needs isolated: true")
		}
		if err != nil {
			m.mu.Unlock()
			return nil, nil, err
		}
	}
	wantIsolated := true
	if !agentExists {
		if isolated != nil {
			wantIsolated = *isolated
		} else if proxy != "" {
			wantIsolated = true
		} else if m.defaultSharedWindow && (m.sharedContextOwner == "" || m.sharedContextOwner == agentID) {
			wantIsolated = false
		}
	}
	m.mu.Unlock()

	if !agentExists {
		var bcID string
		if wantIsolated {
			if m.browser != nil {
				params := map[string]any{
					"disposeOnDetach": true,
				}
				if proxy != "" {
					params["proxyServer"] = proxy
				}
				raw, err := m.browser.Send(ctx, "", "Target.createBrowserContext", params)
				if err != nil {
					return nil, nil, fmt.Errorf("Target.createBrowserContext: %w", err)
				}
				var res struct {
					BrowserContextID string `json:"browserContextId"`
				}
				if err := json.Unmarshal(raw, &res); err != nil {
					return nil, nil, err
				}
				bcID = res.BrowserContextID
			} else {
				bcID = fmt.Sprintf("bc-%d", m.nextID.Add(1))
			}
		}
		ac = &AgentContext{
			AgentID:          agentID,
			BrowserContextID: bcID,
			Isolated:         wantIsolated,
			Proxy:            proxy,
			CreatedAt:        time.Now().UTC(),
		}
		var redundantBC string
		m.mu.Lock()
		if existing, ok := m.agents[agentID]; ok {
			ac = existing
			redundantBC = bcID
		} else {
			m.agents[agentID] = ac
			if !wantIsolated && m.sharedContextOwner == "" {
				m.sharedContextOwner = agentID
			}
		}
		dlBehavior, dlDir := m.downloadBehavior, m.downloadDir
		m.mu.Unlock()
		if redundantBC != "" && m.browser != nil {
			_, _ = m.browser.Send(ctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": redundantBC})
		}

		if m.browser != nil && (dlBehavior != "" || dlDir != "") {
			if dlBehavior == "" {
				dlBehavior = "allowAndName"
			}
			params := map[string]any{
				"behavior":      dlBehavior,
				"eventsEnabled": true,
			}
			if bcID != "" {
				params["browserContextId"] = bcID
			}
			if dlDir != "" && dlBehavior != "deny" {
				params["downloadPath"] = dlDir
			}
			_, _ = m.browser.Send(ctx, "", "Browser.setDownloadBehavior", params)
		}
	}

	if !sessExists {
		m.mu.Lock()
		if existing, ok := m.sessions[sKey]; ok {
			ts = existing
		} else {
			ts = &TaskSession{
				AgentID:    agentID,
				SessionKey: sessionKey,
				GroupColor: tabGroupColors[int(m.nextID.Add(1))%len(tabGroupColors)],
				CreatedAt:  time.Now().UTC(),
			}
			m.sessions[sKey] = ts
		}
		m.mu.Unlock()
	}
	return ac, ts, nil
}

// CreateTab creates a new tab inside (agentID, sessionKey), navigating to initialURL if non-empty.
func (m *Manager) CreateTab(ctx context.Context, agentID, sessionKey, initialURL string) (*Tab, error) {
	return m.CreateTabWithIsolation(ctx, agentID, sessionKey, initialURL, nil)
}

// CreateTabWithIsolation creates a tab inside (agentID, sessionKey) with optional isolation override.
func (m *Manager) CreateTabWithIsolation(ctx context.Context, agentID, sessionKey, initialURL string, isolated *bool) (*Tab, error) {
	if agentID == "" {
		agentID = "default"
	}
	if sessionKey == "" {
		sessionKey = "default"
	}
	ac, ts, err := m.EnsureSessionWithIsolation(ctx, agentID, sessionKey, "", isolated)
	if err != nil {
		return nil, err
	}

	m.mu.RLock()
	total := len(m.tabs)
	agentCount := 0
	for _, tb := range m.tabs {
		if tb.AgentID == agentID {
			agentCount++
		}
	}
	m.mu.RUnlock()

	if total >= m.quotas.MaxTotalTabs {
		return nil, fmt.Errorf("%w: max total tabs (%d) reached", ErrQuotaExceeded, m.quotas.MaxTotalTabs)
	}
	if agentCount >= m.quotas.MaxTabsPerAgent {
		return nil, fmt.Errorf("%w: max tabs per agent (%d) reached for %q", ErrQuotaExceeded, m.quotas.MaxTabsPerAgent, agentID)
	}

	var targetID, cdpSessionID string
	var windowID int
	if m.browser != nil {
		urlToOpen := initialURL
		if urlToOpen == "" {
			urlToOpen = "about:blank"
		}
		targetParams := map[string]any{"url": "about:blank"}
		if ac.BrowserContextID != "" {
			targetParams["browserContextId"] = ac.BrowserContextID
		}
		rawTarget, err := m.browser.Send(ctx, "", "Target.createTarget", targetParams)
		if err != nil {
			return nil, fmt.Errorf("Target.createTarget: %w", err)
		}
		var targetRes struct {
			TargetID string `json:"targetId"`
		}
		if err := json.Unmarshal(rawTarget, &targetRes); err != nil {
			return nil, err
		}
		targetID = targetRes.TargetID

		if cdpSessionID, err = m.attach(ctx, targetID); err != nil {
			return nil, err
		}

		if urlToOpen != "about:blank" {
			_, _ = m.browser.Send(ctx, cdpSessionID, "Page.navigate", map[string]any{"url": urlToOpen})
		}
		windowID = m.windowOf(ctx, targetID)
	} else {
		n := m.nextID.Add(1)
		targetID = fmt.Sprintf("target-%d", n)
		cdpSessionID = fmt.Sprintf("cdp-%d", n)
	}

	tab := &Tab{
		ID:               fmt.Sprintf("tab-%d", m.nextID.Add(1)),
		TargetID:         targetID,
		SessionID:        cdpSessionID,
		BrowserContextID: ac.BrowserContextID,
		WindowID:         windowID,
		AgentID:          agentID,
		SessionKey:       sessionKey,
		URL:              initialURL,
		CreatedAt:        time.Now().UTC(),
	}

	m.register(ctx, tab, ts.GroupColor)
	return tab, nil
}

// attach opens a session for a page and turns on what every tab needs.
func (m *Manager) attach(ctx context.Context, targetID string) (string, error) {
	raw, err := m.browser.Send(ctx, "", "Target.attachToTarget", map[string]any{
		"targetId": targetID,
		"flatten":  true,
	})
	if err != nil {
		return "", fmt.Errorf("Target.attachToTarget: %w", err)
	}
	var res struct {
		SessionID string `json:"sessionId"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", err
	}
	if _, err := m.browser.Send(ctx, res.SessionID, "Page.enable", nil); err != nil {
		return "", fmt.Errorf("Page.enable: %w", err)
	}
	// Enable DOM/Accessibility without calling Runtime.enable.
	_, _ = m.browser.Send(ctx, res.SessionID, "DOM.enable", nil)
	_, _ = m.browser.Send(ctx, res.SessionID, "Accessibility.enable", nil)
	_, _ = m.browser.Send(ctx, res.SessionID, "Page.setInterceptFileChooserDialog", map[string]any{"enabled": true})
	_ = m.ctrl.SetAgentControlled(ctx, targetID)
	return res.SessionID, nil
}

func (m *Manager) windowOf(ctx context.Context, targetID string) int {
	var res struct {
		WindowID int `json:"windowId"`
	}
	if raw, err := m.browser.Send(ctx, "", "Browser.getWindowForTarget", map[string]any{"targetId": targetID}); err == nil {
		_ = json.Unmarshal(raw, &res)
	}
	return res.WindowID
}

func (m *Manager) register(ctx context.Context, tab *Tab, groupColor string) {
	m.mu.Lock()
	m.tabs[tab.ID] = tab
	m.byTarget[tab.TargetID] = tab.ID
	m.byCDP[tab.SessionID] = tab.ID
	m.mu.Unlock()

	if m.browser != nil {
		// After registering the tab, so that the sessions of its iframes can be matched to it.
		_, _ = m.browser.Send(ctx, tab.SessionID, "Target.setAutoAttach", AutoAttachFrames())
	}
	if m.ctrl != nil && m.ctrl.Available() {
		m.syncSessionTabGroup(ctx, tab.AgentID, tab.SessionKey, groupColor)
	}
}

// AdoptTab gives a page that a tab opened to the same agent and session.
func (m *Manager) AdoptTab(ctx context.Context, opener *Tab, targetID, url, title string) (*Tab, error) {
	cdpSessionID, err := m.attach(ctx, targetID)
	if err != nil {
		return nil, err
	}
	tab := &Tab{
		ID:        fmt.Sprintf("tab-%d", m.nextID.Add(1)),
		TargetID:  targetID,
		SessionID: cdpSessionID,
		WindowID:  m.windowOf(ctx, targetID),
		URL:       url,
		Title:     title,
		CreatedAt: time.Now().UTC(),
	}
	var color string
	m.mu.RLock()
	tab.AgentID, tab.SessionKey, tab.BrowserContextID = opener.AgentID, opener.SessionKey, opener.BrowserContextID
	if ts, ok := m.sessions[sessionMapKey(tab.AgentID, tab.SessionKey)]; ok {
		color = ts.GroupColor
	}
	m.mu.RUnlock()
	m.register(ctx, tab, color)
	return tab, nil
}

// ForgetTab removes a tab that is already closed from tracking.
func (m *Manager) ForgetTab(tab *Tab) {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tabs, tab.ID)
	delete(m.byTarget, tab.TargetID)
	delete(m.byCDP, tab.SessionID)
}

func (m *Manager) syncSessionTabGroup(ctx context.Context, agentID, sessionKey, color string) {
	m.mu.RLock()
	var targetIDs []string
	for _, tb := range m.tabs {
		if tb.AgentID == agentID && tb.SessionKey == sessionKey {
			targetIDs = append(targetIDs, tb.TargetID)
		}
	}
	m.mu.RUnlock()
	if len(targetIDs) > 0 {
		_ = m.ctrl.SyncTabGroup(ctx, targetIDs, agentID+" / "+sessionKey, color)
	}
}

// GetTabForAgent enforces tenant isolation and lock ownership, returning the Tab if permitted.
func (m *Manager) GetTabForAgent(tabID, agentID string, isAdmin bool) (*Tab, error) {
	m.mu.RLock()
	tab, ok := m.tabs[tabID]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %s", ErrTabNotFound, tabID)
	}
	if !isAdmin && agentID != "" && tab.AgentID != agentID {
		return nil, fmt.Errorf("%w: %s owned by %s", ErrAccessDenied, tabID, tab.AgentID)
	}
	m.mu.RLock()
	lockedBy := tab.LockedBy
	exp := tab.LockExpiresAt
	m.mu.RUnlock()
	if lockedBy != "" && lockedBy != agentID && time.Now().Before(exp) {
		return nil, fmt.Errorf("%w: %s locked by %s", ErrTabLocked, tabID, lockedBy)
	}
	return tab, nil
}

// LookupByCDPSession maps a CDP sessionId or targetId back to a Tab.
func (m *Manager) LookupByCDPSession(sessionID string) (*Tab, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tabID, ok := m.byCDP[sessionID]
	if !ok {
		return nil, false
	}
	tab, ok := m.tabs[tabID]
	return tab, ok
}

// GetTab returns a tab by ID.
func (m *Manager) GetTab(tabID string) (*Tab, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tab, ok := m.tabs[tabID]
	return tab, ok
}

// AutoAttachFrames are the Target.setAutoAttach parameters that open a session for each iframe running
// in another process.
func AutoAttachFrames() map[string]any {
	return map[string]any{
		"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true,
		"filter": []map[string]any{{"type": "iframe"}},
	}
}

// LookupByTarget maps a CDP targetId back to a Tab.
func (m *Manager) LookupByTarget(targetID string) (*Tab, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	tabID, ok := m.byTarget[targetID]
	if !ok {
		return nil, false
	}
	tab, ok := m.tabs[tabID]
	return tab, ok
}

// WithTabLock serializes operations on a single tab while allowing other tabs to run concurrently.
func (m *Manager) WithTabLock(tabID, agentID string, isAdmin bool, fn func(*Tab) error) error {
	tab, err := m.GetTabForAgent(tabID, agentID, isAdmin)
	if err != nil {
		return err
	}
	tab.opMu.Lock()
	defer tab.opMu.Unlock()
	return fn(tab)
}

// ListTabs returns all tabs visible to agentID (or all if isAdmin), oldest first.
func (m *Manager) ListTabs(agentID, sessionKey string, isAdmin bool) []Tab {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]Tab, 0, len(m.tabs))
	for _, tb := range m.tabs {
		if !isAdmin && agentID != "" && tb.AgentID != agentID {
			continue
		}
		if sessionKey != "" && tb.SessionKey != sessionKey {
			continue
		}
		out = append(out, Tab{
			ID:               tb.ID,
			TargetID:         tb.TargetID,
			SessionID:        tb.SessionID,
			BrowserContextID: tb.BrowserContextID,
			WindowID:         tb.WindowID,
			AgentID:          tb.AgentID,
			SessionKey:       tb.SessionKey,
			URL:              tb.URL,
			Title:            tb.Title,
			Muted:            tb.Muted,
			Audible:          tb.Audible,
			LockedBy:         tb.LockedBy,
			LockExpiresAt:    tb.LockExpiresAt,
			CreatedAt:        tb.CreatedAt,
		})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].CreatedAt.Before(out[j].CreatedAt) })
	return out
}

// ListSessions returns active task sessions and their tab counts.
type SessionSummary struct {
	AgentID          string    `json:"agent_id"`
	SessionKey       string    `json:"session_key"`
	BrowserContextID string    `json:"browser_context_id"`
	GroupColor       string    `json:"group_color"`
	TabCount         int       `json:"tab_count"`
	TabIDs           []string  `json:"tab_ids"`
	CreatedAt        time.Time `json:"created_at"`
}

func (m *Manager) ListSessions(agentID string, isAdmin bool) []SessionSummary {
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]SessionSummary, 0, len(m.sessions))
	for _, ts := range m.sessions {
		if !isAdmin && agentID != "" && ts.AgentID != agentID {
			continue
		}
		var bcID string
		if ac, ok := m.agents[ts.AgentID]; ok {
			bcID = ac.BrowserContextID
		}
		tabIDs := []string{}
		for _, tb := range m.tabs {
			if tb.AgentID == ts.AgentID && tb.SessionKey == ts.SessionKey {
				tabIDs = append(tabIDs, tb.ID)
			}
		}
		out = append(out, SessionSummary{
			AgentID:          ts.AgentID,
			SessionKey:       ts.SessionKey,
			BrowserContextID: bcID,
			GroupColor:       ts.GroupColor,
			TabCount:         len(tabIDs),
			TabIDs:           tabIDs,
			CreatedAt:        ts.CreatedAt,
		})
	}
	return out
}

// CloseTab closes a single tab and removes it from tracking.
func (m *Manager) CloseTab(ctx context.Context, tabID, agentID string, isAdmin bool) error {
	tab, err := m.GetTabForAgent(tabID, agentID, isAdmin)
	if err != nil {
		return err
	}
	if m.browser != nil {
		_, _ = m.browser.Send(ctx, "", "Target.closeTarget", map[string]any{"targetId": tab.TargetID})
	}
	m.ForgetTab(tab)
	return nil
}

// CloseSession closes all tabs in (agentID, sessionKey), or the entire AgentContext if sessionKey == "".
func (m *Manager) CloseSession(ctx context.Context, agentID, sessionKey string) ([]string, error) {
	m.mu.Lock()
	var toClose []*Tab
	for _, tb := range m.tabs {
		if tb.AgentID != agentID {
			continue
		}
		if sessionKey != "" && tb.SessionKey != sessionKey {
			continue
		}
		toClose = append(toClose, tb)
	}
	for _, tb := range toClose {
		delete(m.tabs, tb.ID)
		delete(m.byTarget, tb.TargetID)
		delete(m.byCDP, tb.SessionID)
	}
	var disposeContextID string
	if sessionKey == "" {
		if ac, ok := m.agents[agentID]; ok {
			disposeContextID = ac.BrowserContextID
			delete(m.agents, agentID)
		}
		if m.sharedContextOwner == agentID {
			m.sharedContextOwner = ""
		}
		for k, ts := range m.sessions {
			if ts.AgentID == agentID {
				delete(m.sessions, k)
			}
		}
	} else {
		delete(m.sessions, sessionMapKey(agentID, sessionKey))
	}
	m.mu.Unlock()

	closedIDs := make([]string, 0, len(toClose))
	for _, tb := range toClose {
		closedIDs = append(closedIDs, tb.ID)
		if m.browser != nil {
			_, _ = m.browser.Send(ctx, "", "Target.closeTarget", map[string]any{"targetId": tb.TargetID})
		}
	}
	if disposeContextID != "" && m.browser != nil {
		_, _ = m.browser.Send(ctx, "", "Target.disposeBrowserContext", map[string]any{"browserContextId": disposeContextID})
	}
	return closedIDs, nil
}

// TransferTab hands ownership of a tab to another agent/sessionKey.
func (m *Manager) TransferTab(ctx context.Context, tabID, fromAgent, toAgent, toSessionKey string, isAdmin bool) (*Tab, error) {
	if toAgent == "" {
		return nil, errors.New("to_agent_id is required")
	}
	if toSessionKey == "" {
		toSessionKey = "default"
	}
	if fromAgent != "" { // Before creating a session for toAgent.
		if _, err := m.GetTabForAgent(tabID, fromAgent, isAdmin); err != nil {
			return nil, err
		}
	}
	ac, ts, err := m.EnsureSession(ctx, toAgent, toSessionKey, "")
	if err != nil {
		return nil, err
	}

	m.mu.Lock()
	tab, ok := m.tabs[tabID]
	if !ok {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s", ErrTabNotFound, tabID)
	}
	if !isAdmin && fromAgent != "" && tab.AgentID != fromAgent {
		m.mu.Unlock()
		return nil, fmt.Errorf("%w: %s owned by %s", ErrAccessDenied, tabID, tab.AgentID)
	}
	tab.AgentID = toAgent
	tab.SessionKey = toSessionKey
	tab.LockedBy = ""
	tab.LockExpiresAt = time.Time{}
	_ = ac
	m.mu.Unlock()

	if m.ctrl != nil && m.ctrl.Available() {
		m.syncSessionTabGroup(ctx, toAgent, toSessionKey, ts.GroupColor)
	}
	return tab, nil
}

// LockTab acquires a TTL-bounded exclusive interaction lease on one of agentID's tabs (or any if isAdmin).
func (m *Manager) LockTab(tabID, agentID string, isAdmin bool, ttl time.Duration) (time.Time, error) {
	if ttl <= 0 {
		ttl = 30 * time.Second
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	tab, ok := m.tabs[tabID]
	if !ok {
		return time.Time{}, fmt.Errorf("%w: %s", ErrTabNotFound, tabID)
	}
	if !isAdmin && tab.AgentID != agentID {
		return time.Time{}, fmt.Errorf("%w: %s owned by %s", ErrAccessDenied, tabID, tab.AgentID)
	}
	now := time.Now()
	if tab.LockedBy != "" && tab.LockedBy != agentID && now.Before(tab.LockExpiresAt) {
		return time.Time{}, fmt.Errorf("%w: held by %s until %s", ErrTabLocked, tab.LockedBy, tab.LockExpiresAt.Format(time.RFC3339))
	}
	tab.LockedBy = agentID
	tab.LockExpiresAt = now.Add(ttl)
	return tab.LockExpiresAt, nil
}

// UnlockTab releases an exclusive lease held by agentID (or any owner if isAdmin).
func (m *Manager) UnlockTab(tabID, agentID string, isAdmin bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	tab, ok := m.tabs[tabID]
	if !ok {
		return fmt.Errorf("%w: %s", ErrTabNotFound, tabID)
	}
	if !isAdmin && tab.AgentID != agentID {
		return fmt.Errorf("%w: %s owned by %s", ErrAccessDenied, tabID, tab.AgentID)
	}
	if !isAdmin && tab.LockedBy != "" && tab.LockedBy != agentID && time.Now().Before(tab.LockExpiresAt) {
		return fmt.Errorf("%w: held by %s", ErrTabLocked, tab.LockedBy)
	}
	tab.LockedBy = ""
	tab.LockExpiresAt = time.Time{}
	return nil
}

// UpdateTabMeta updates cached URL/title/audio fields on a tab.
func (m *Manager) UpdateTabMeta(tabID string, fn func(*Tab)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if tb, ok := m.tabs[tabID]; ok && fn != nil {
		fn(tb)
	}
}

// ExportState exports cookies (and localStorage from an active tab if present) for agentID.
func (m *Manager) ExportState(ctx context.Context, agentID string) (ExportedState, error) {
	m.mu.RLock()
	ac, ok := m.agents[agentID]
	var sampleTab *Tab
	for _, tb := range m.tabs {
		if tb.AgentID == agentID {
			sampleTab = tb
			break
		}
	}
	m.mu.RUnlock()
	if !ok {
		return ExportedState{}, fmt.Errorf("%w: agent %s", ErrSessionNotFound, agentID)
	}

	out := ExportedState{
		AgentID:    agentID,
		Cookies:    json.RawMessage("[]"),
		ExportedAt: time.Now().UTC(),
	}
	if m.browser != nil {
		cookieParams := map[string]any{}
		if ac.BrowserContextID != "" {
			cookieParams["browserContextId"] = ac.BrowserContextID
		}
		raw, err := m.browser.Send(ctx, "", "Storage.getCookies", cookieParams)
		if err == nil {
			var res struct {
				Cookies json.RawMessage `json:"cookies"`
			}
			if json.Unmarshal(raw, &res) == nil && len(res.Cookies) > 0 {
				out.Cookies = res.Cookies
			}
		}
		if sampleTab != nil {
			lsRaw, err := m.evalInTab(ctx, sampleTab, `JSON.stringify(Object.assign({}, localStorage))`)
			if err == nil {
				var lsJSON string
				if json.Unmarshal(lsRaw, &lsJSON) == nil && lsJSON != "" {
					var lsMap map[string]string
					if json.Unmarshal([]byte(lsJSON), &lsMap) == nil {
						out.LocalStorage = lsMap
					}
				}
			}
		}
	}
	return out, nil
}

// ImportState imports cookies (and optional localStorage on the first active tab) into agentID's BrowserContext.
func (m *Manager) ImportState(ctx context.Context, agentID string, state ExportedState) error {
	ac, _, err := m.EnsureSession(ctx, agentID, "default", "")
	if err != nil {
		return err
	}
	if m.browser == nil {
		return nil
	}
	if len(state.Cookies) > 0 && string(state.Cookies) != "null" {
		var cookies any
		if err := json.Unmarshal(state.Cookies, &cookies); err == nil {
			cookieParams := map[string]any{"cookies": cookies}
			if ac.BrowserContextID != "" {
				cookieParams["browserContextId"] = ac.BrowserContextID
			}
			if _, err := m.browser.Send(ctx, "", "Storage.setCookies", cookieParams); err != nil {
				return fmt.Errorf("Storage.setCookies: %w", err)
			}
		}
	}
	if len(state.LocalStorage) > 0 {
		m.mu.RLock()
		var sampleTab *Tab
		for _, tb := range m.tabs {
			if tb.AgentID == agentID {
				sampleTab = tb
				break
			}
		}
		m.mu.RUnlock()
		if sampleTab != nil {
			b, _ := json.Marshal(state.LocalStorage)
			_, _ = m.evalInTab(ctx, sampleTab, fmt.Sprintf(`(() => { const d = %s; for (const [k,v] of Object.entries(d)) localStorage.setItem(k, v); return true; })()`, string(b)))
		}
	}
	return nil
}

func (m *Manager) evalInTab(ctx context.Context, tab *Tab, expr string) (json.RawMessage, error) {
	if m.ctrl != nil && m.ctrl.Available() {
		if raw, err := m.ctrl.ExecuteInIsolatedWorld(ctx, tab.TargetID, expr); err == nil {
			return raw, nil
		}
	}
	// Isolated world via CDP without calling Runtime.enable.
	rawWorld, err := m.browser.Send(ctx, tab.SessionID, "Page.createIsolatedWorld", map[string]any{
		"frameId":             tab.TargetID,
		"worldName":           "argentum_internal",
		"grantUniveralAccess": true,
	})
	params := map[string]any{
		"expression":    expr,
		"awaitPromise":  true,
		"returnByValue": true,
	}
	if err == nil {
		var wRes struct {
			ExecutionContextID int `json:"executionContextId"`
		}
		if json.Unmarshal(rawWorld, &wRes) == nil && wRes.ExecutionContextID > 0 {
			params["contextId"] = wRes.ExecutionContextID
		}
	}
	raw, err := m.browser.Send(ctx, tab.SessionID, "Runtime.evaluate", params)
	if err != nil {
		return nil, err
	}
	var evalRes struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
	}
	if err := json.Unmarshal(raw, &evalRes); err != nil {
		return nil, err
	}
	return evalRes.Result.Value, nil
}

// SetDownloadBehavior configures download behavior on the default context and all active agent BrowserContexts.
func (m *Manager) SetDownloadBehavior(ctx context.Context, behavior, dir string) error {
	m.mu.Lock()
	m.downloadBehavior = behavior
	m.downloadDir = dir
	bcIDs := make([]string, 0, len(m.agents))
	for _, ac := range m.agents {
		if ac.BrowserContextID != "" {
			bcIDs = append(bcIDs, ac.BrowserContextID)
		}
	}
	m.mu.Unlock()

	if m.browser == nil {
		return nil
	}
	apply := func(bcID string) error {
		params := map[string]any{
			"behavior":      behavior,
			"eventsEnabled": true,
		}
		if bcID != "" {
			params["browserContextId"] = bcID
		}
		if dir != "" && behavior != "deny" {
			params["downloadPath"] = dir
		}
		_, err := m.browser.Send(ctx, "", "Browser.setDownloadBehavior", params)
		return err
	}
	if err := apply(""); err != nil {
		return err
	}
	for _, bcID := range bcIDs {
		if err := apply(bcID); err != nil {
			return err
		}
	}
	return nil
}

// CleanupAgent releases all locks held by agentID and returns its owned tab IDs for key/stream cleanup.
func (m *Manager) CleanupAgent(agentID string) []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	var owned []string
	for _, tb := range m.tabs {
		if tb.LockedBy == agentID {
			tb.LockedBy = ""
			tb.LockExpiresAt = time.Time{}
		}
		if tb.AgentID == agentID {
			owned = append(owned, tb.ID)
		}
	}
	return owned
}
