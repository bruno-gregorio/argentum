package mcp

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/bruno-gregorio/argentum/argentum/go/internal/cdp"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/control"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/dommirror"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/events"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/input"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/media"
	"github.com/bruno-gregorio/argentum/argentum/go/internal/session"
)

// startupBrowserCallTimeout bounds browser calls made before the MCP port is served.
const startupBrowserCallTimeout = 2 * time.Second

// ServerConfig configures the bundled Go MCP server.
type ServerConfig struct {
	Browser           *cdp.Browser
	Control           *control.Client
	Port              int
	BaseURL           string
	AllowUploadDirs   []string
	DownloadDir       string
	DOMMirrorDir      string
	Quotas            session.Quotas
	DefaultAgentID    string
	DefaultStealthOn  bool
	IsolatedByDefault bool
}

type mcpSession struct {
	ID           string
	AgentID      string
	SessionKey   string
	IsAdmin      bool
	ListenEvents bool
	ResourceSubs map[string]bool
	SSECh        chan RPCNotification
	Done         chan struct{}
	closeOnce    sync.Once
}

func (s *mcpSession) close() {
	s.closeOnce.Do(func() {
		close(s.Done)
	})
}

type netRequestEntry struct {
	RequestID   string            `json:"request_id"`
	URL         string            `json:"url"`
	Method      string            `json:"method"`
	Type        string            `json:"type,omitempty"`
	Status      int               `json:"status,omitempty"`
	StatusText  string            `json:"status_text,omitempty"`
	Headers     map[string]string `json:"headers,omitempty"`
	FailedError string            `json:"failed_error,omitempty"`
	Timestamp   time.Time         `json:"timestamp"`

	session string // CDP session that has the response body
}

type consoleEntry struct {
	Level     string    `json:"level"`
	Text      string    `json:"text"`
	Source    string    `json:"source,omitempty"`
	Timestamp time.Time `json:"timestamp"`
}

type pendingChooser struct {
	EventID       string
	TabID         string
	CDPSessionID  string
	BackendNodeID int64
	PickerID      string // set for showOpenFilePicker() and friends, which have no <input>
	Mode          string // selectSingle, selectMultiple, save, directory
}

type pendingAuth struct {
	EventID  string
	TabID    string
	PromptID string
}

type tabRuntimeState struct {
	mu             sync.Mutex
	refs           map[string]nodeRef // "e1" from page_snapshot, "d1" from dom_mirror
	netLogs        []netRequestEntry
	consoleLogs    []consoleEntry
	tracingData    []json.RawMessage
	tracingDone    chan struct{}
	networkOn      bool
	consoleOn      bool
	fetchOn        bool
	netConditions  map[string]any
	vpW            float64
	vpH            float64
	vpAt           time.Time
	domMirrorPath  string
	domMirrorRev   int64
	domMirrorLive  bool
	domMirrorPrune bool
	domMirrorTimer *time.Timer
}

func newTabRuntimeState() *tabRuntimeState {
	return &tabRuntimeState{
		refs: make(map[string]nodeRef),
	}
}

// Server exposes Argentum browser automation over MCP Streamable HTTP, stdio, and passive /streams/... routes.
type Server struct {
	cfg      ServerConfig
	browser  *cdp.Browser
	ctrl     *control.Client
	sessions *session.Manager
	input    *input.Engine
	events   *events.Broker
	media    *media.Manager

	downloadDir      string
	domMirrorDir     string
	ownsDOMMirrorDir bool
	unsubCDP         func()
	unsubCtrl        func()

	mu          sync.RWMutex
	mcpSessions map[string]*mcpSession
	tabRuntime  map[string]*tabRuntimeState

	framesMu      sync.Mutex
	frameSessions map[string]frameSession    // by CDP session
	frameTabs     map[string]string          // iframe ID -> tab ID
	choosers      map[string]*pendingChooser // eventID -> chooser
	auths         map[string]*pendingAuth    // eventID -> auth
	tools         []toolEntry
	toolMap       map[string]toolEntry
	seqID         atomic.Int64
}

type toolEntry struct {
	Def     ToolDef
	Handler func(ctx context.Context, sess *mcpSession, args map[string]any) (ToolCallResult, error)
}

// NewServer constructs a ready-to-serve Argentum MCP Server.
func NewServer(cfg ServerConfig) *Server {
	if cfg.DownloadDir == "" {
		if tmp, err := os.MkdirTemp("", "argentum-downloads-*"); err == nil {
			cfg.DownloadDir = tmp
		}
	}
	ownsDOMMirrorDir := false
	if cfg.DOMMirrorDir == "" {
		if tmp, err := os.MkdirTemp("", "argentum-mcp-dom-*"); err == nil {
			cfg.DOMMirrorDir = tmp
			ownsDOMMirrorDir = true
		}
	}
	if cfg.DefaultAgentID == "" {
		cfg.DefaultAgentID = "default"
	}

	pol := events.DefaultPolicyConfig()
	pol.DownloadDir = cfg.DownloadDir

	s := &Server{
		cfg:              cfg,
		browser:          cfg.Browser,
		ctrl:             cfg.Control,
		events:           events.NewBroker(pol),
		downloadDir:      cfg.DownloadDir,
		domMirrorDir:     cfg.DOMMirrorDir,
		ownsDOMMirrorDir: ownsDOMMirrorDir,
		mcpSessions:      make(map[string]*mcpSession),
		tabRuntime:       make(map[string]*tabRuntimeState),
		frameSessions:    make(map[string]frameSession),
		frameTabs:        make(map[string]string),
		choosers:         make(map[string]*pendingChooser),
		auths:            make(map[string]*pendingAuth),
	}
	s.sessions = session.NewManager(cfg.Browser, cfg.Control, cfg.Quotas)
	s.sessions.SetDefaultSharedWindow(!cfg.IsolatedByDefault)
	s.input = input.NewEngine(&serverInputDispatcher{s: s})
	s.media = media.NewManager(&serverMediaBackend{s: s})

	s.registerTools()

	if s.browser != nil {
		s.unsubCDP = s.browser.AddEventHandler(s.handleCDPEvent)
		if cfg.DownloadDir != "" {
			ctx, cancel := context.WithTimeout(context.Background(), startupBrowserCallTimeout)
			_ = s.sessions.SetDownloadBehavior(ctx, "allowAndName", cfg.DownloadDir)
			cancel()
		}
	}
	if s.ctrl != nil {
		s.unsubCtrl = s.ctrl.OnEvent(s.handleControlEvent)
	}

	// Fan out broker events into subscribed MCP sessions.
	subCh, _ := s.events.Subscribe("*", "", 256)
	go s.fanoutLoop(subCh)

	return s
}

// Close releases CDP/Control subscriptions and stops any active on-demand media streams.
func (s *Server) Close() {
	if s.unsubCDP != nil {
		s.unsubCDP()
	}
	if s.unsubCtrl != nil {
		s.unsubCtrl()
	}
	s.clearAllDOMMirrors()
	s.mu.Lock()
	for _, ms := range s.mcpSessions {
		ms.close()
	}
	s.mu.Unlock()
}

// MediaManager returns the on-demand media manager (for passive route mounting or diagnostics).
func (s *Server) MediaManager() *media.Manager {
	return s.media
}

// Handler returns an http.Handler serving /mcp, /healthz, and passive /streams/... endpoints.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/mcp", rejectPages(s.handleMCPHTTP))
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		v, a := s.media.Counts(r.Context())
		_ = json.NewEncoder(w).Encode(map[string]any{
			"ok":              true,
			"server":          "argentum-mcp",
			"port":            s.cfg.Port,
			"video_capturers": v,
			"audio_capturers": a,
		})
	})
	mux.HandleFunc("/open", rejectPages(s.handleOpen))
	s.media.RegisterRoutes(mux)
	return rejectOtherWebsites(mux)
}

func (s *Server) runtimeFor(tabID string) *tabRuntimeState {
	s.mu.Lock()
	defer s.mu.Unlock()
	rt, ok := s.tabRuntime[tabID]
	if !ok {
		rt = newTabRuntimeState()
		s.tabRuntime[tabID] = rt
	}
	return rt
}

func (s *Server) fanoutLoop(ch <-chan events.Event) {
	for ev := range ch {
		s.mu.RLock()
		targets := make([]*mcpSession, 0, len(s.mcpSessions))
		for _, ms := range s.mcpSessions {
			if !ms.IsAdmin && ev.AgentID != "" && ms.AgentID != ev.AgentID {
				continue
			}
			if !ms.IsAdmin && ms.SessionKey != "" && ev.SessionKey != "" && ms.SessionKey != ev.SessionKey {
				continue
			}
			if ms.ListenEvents || ms.ResourceSubs["argentum://events/pending"] {
				targets = append(targets, ms)
			}
		}
		s.mu.RUnlock()

		for _, ms := range targets {
			if ms.ListenEvents {
				s.pushNotif(ms, RPCNotification{
					JSONRPC: "2.0",
					Method:  "notifications/argentum/event",
					Params:  ev,
				})
			}
			if ms.ResourceSubs["argentum://events/pending"] {
				s.pushNotif(ms, RPCNotification{
					JSONRPC: "2.0",
					Method:  "notifications/resources/updated",
					Params:  map[string]any{"uri": "argentum://events/pending"},
				})
			}
		}
	}
}

func (s *Server) pushNotif(ms *mcpSession, notif RPCNotification) {
	select {
	case <-ms.Done:
		return
	case ms.SSECh <- notif:
	default:
	}
}

func (s *Server) handleControlEvent(method string, params json.RawMessage) {
	switch method {
	case "tab.audioChanged":
		var p struct {
			TargetID string `json:"target_id"`
			Muted    bool   `json:"muted"`
			Audible  bool   `json:"audible"`
		}
		if json.Unmarshal(params, &p) == nil {
			if tb, ok := s.sessions.LookupByTarget(p.TargetID); ok {
				s.sessions.UpdateTabMeta(tb.ID, func(t *session.Tab) {
					t.Muted = p.Muted
					t.Audible = p.Audible
				})
				s.events.Publish(events.Event{
					Kind:       events.KindTabAudioChanged,
					AgentID:    tb.AgentID,
					SessionKey: tb.SessionKey,
					TabID:      tb.ID,
					Data:       map[string]any{"muted": p.Muted, "audible": p.Audible},
				})
			}
		}
	case "auth.required":
		s.handleAuthRequired(params)
	case "auth.dismissed":
		var p struct {
			AuthID string `json:"auth_id"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.dropPrompt(p.AuthID)
		}
	case "permission.requested":
		s.handlePermissionRequested(params)
	case "permission.closed":
		var p struct {
			PermissionID string `json:"permission_id"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.dropPrompt(p.PermissionID)
		}
	case "filePicker.opened":
		s.handleFilePickerOpened(params)
	case "filePicker.closed":
		var p struct {
			PickerID string `json:"picker_id"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.dropPrompt(p.PickerID)
		}
	case "media.videoFrame":
		var p struct {
			StreamID string `json:"stream_id"`
			Data     []byte `json:"data"`
			Width    int    `json:"width"`
			Height   int    `json:"height"`
		}
		if json.Unmarshal(params, &p) == nil && p.StreamID != "" {
			s.media.PublishNativeVideoFrame(p.StreamID, p.Data, p.Width, p.Height)
		}
	case "media.audioChunk":
		var p struct {
			StreamID   string  `json:"stream_id"`
			Data       []byte  `json:"data"`
			SampleRate int     `json:"sample_rate"`
			Channels   int     `json:"channels"`
			RMS        float64 `json:"rms"`
		}
		if json.Unmarshal(params, &p) == nil && p.StreamID != "" {
			s.media.PublishNativeAudioChunk(p.StreamID, p.Data, p.SampleRate, p.Channels, p.RMS)
		}
	}
}

func (s *Server) handleCDPEvent(method, sessionID string, params json.RawMessage) {
	tab, hasTab := s.sessions.LookupByCDPSession(sessionID)
	inFrame := false
	if !hasTab {
		tab, hasTab = s.tabOfFrameSession(sessionID)
		inFrame = hasTab
	}
	s.trackFrames(method, sessionID, tab, params)

	switch method {
	case "Page.javascriptDialogOpening":
		if !hasTab {
			return
		}
		var p struct {
			URL               string `json:"url"`
			Message           string `json:"message"`
			Type              string `json:"type"`
			DefaultPrompt     string `json:"defaultPrompt"`
			HasBrowserHandler bool   `json:"hasBrowserHandler"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		pol := s.events.DialogPolicy(tab.AgentID)
		if pol == events.PolicyAutoAccept || pol == events.PolicyAutoDismiss {
			accept := pol == events.PolicyAutoAccept
			go func() {
				_, _ = s.browser.Send(context.Background(), tab.SessionID, "Page.handleJavaScriptDialog", map[string]any{
					"accept":     accept,
					"promptText": p.DefaultPrompt,
				})
			}()
			s.events.Publish(events.Event{
				Kind:       events.KindDialogOpened,
				AgentID:    tab.AgentID,
				SessionKey: tab.SessionKey,
				TabID:      tab.ID,
				Pending:    false,
				Resolved:   true,
				Data: map[string]any{
					"type":           p.Type,
					"message":        p.Message,
					"default_prompt": p.DefaultPrompt,
					"auto_policy":    string(pol),
				},
			})
			return
		}
		s.events.Publish(events.Event{
			Kind:       events.KindDialogOpened,
			AgentID:    tab.AgentID,
			SessionKey: tab.SessionKey,
			TabID:      tab.ID,
			Pending:    true,
			Data: map[string]any{
				"type":           p.Type,
				"message":        p.Message,
				"default_prompt": p.DefaultPrompt,
				"url":            p.URL,
			},
		})

	case "Page.fileChooserOpened":
		if !hasTab {
			return
		}
		var p struct {
			BackendNodeID int64  `json:"backendNodeId"`
			Mode          string `json:"mode"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return
		}
		if p.BackendNodeID == 0 {
			return // A File System Access picker: ControlBridge sends "filePicker.opened".
		}
		ev := s.events.Publish(events.Event{
			Kind:       events.KindFileChooserOpened,
			AgentID:    tab.AgentID,
			SessionKey: tab.SessionKey,
			TabID:      tab.ID,
			Pending:    true,
			Data: map[string]any{
				"mode":            p.Mode,
				"backend_node_id": p.BackendNodeID,
			},
		})
		s.mu.Lock()
		s.choosers[ev.ID] = &pendingChooser{
			EventID:       ev.ID,
			TabID:         tab.ID,
			CDPSessionID:  sessionID,
			BackendNodeID: p.BackendNodeID,
			Mode:          p.Mode,
		}
		s.mu.Unlock()

	case "Browser.downloadWillBegin":
		var p struct {
			FrameID           string `json:"frameId"`
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if err := json.Unmarshal(params, &p); err != nil || p.GUID == "" {
			return
		}
		agentID, sessKey, tabID := s.cfg.DefaultAgentID, "", ""
		if hasTab {
			agentID, sessKey, tabID = tab.AgentID, tab.SessionKey, tab.ID
		} else if tb, ok := s.tabOfFrame(p.FrameID); ok {
			agentID, sessKey, tabID = tb.AgentID, tb.SessionKey, tb.ID
		}
		savePath := ""
		if s.downloadDir != "" && p.SuggestedFilename != "" {
			savePath = filepath.Join(s.downloadDir, filepath.Base(p.SuggestedFilename))
		}
		rec := s.events.UpsertDownload(events.DownloadRecord{
			ID:                p.GUID,
			GUID:              p.GUID,
			AgentID:           agentID,
			SessionKey:        sessKey,
			TabID:             tabID,
			URL:               p.URL,
			SuggestedFilename: p.SuggestedFilename,
			SavePath:          savePath,
			State:             "inProgress",
		})
		s.events.Publish(events.Event{
			ID:         "dl-" + p.GUID,
			Kind:       events.KindDownloadStarted,
			AgentID:    rec.AgentID,
			SessionKey: rec.SessionKey,
			TabID:      rec.TabID,
			Pending:    false,
			Data: map[string]any{
				"download_id":        rec.ID,
				"url":                rec.URL,
				"suggested_filename": rec.SuggestedFilename,
				"save_path":          rec.SavePath,
			},
		})

	case "Browser.downloadProgress":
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
		prev, _ := s.events.GetDownload(p.GUID)
		savePath := p.FilePath
		if savePath == "" {
			savePath = prev.SavePath
		}
		if savePath == "" && s.downloadDir != "" {
			// With allowAndName behavior, Chromium writes files named by GUID in downloadPath.
			cand := filepath.Join(s.downloadDir, p.GUID)
			if _, err := os.Stat(cand); err == nil {
				savePath = cand
			}
		}
		rec := s.events.UpsertDownload(events.DownloadRecord{
			ID:            p.GUID,
			GUID:          p.GUID,
			State:         p.State,
			TotalBytes:    int64(p.TotalBytes),
			ReceivedBytes: int64(p.ReceivedBytes),
			SavePath:      savePath,
		})
		kind := events.KindDownloadProgress
		switch p.State {
		case "completed":
			kind = events.KindDownloadCompleted
		case "canceled":
			kind = events.KindDownloadFailed
		}
		s.events.Publish(events.Event{
			Kind:       kind,
			AgentID:    rec.AgentID,
			SessionKey: rec.SessionKey,
			TabID:      rec.TabID,
			Data: map[string]any{
				"download_id":    rec.ID,
				"state":          rec.State,
				"total_bytes":    rec.TotalBytes,
				"received_bytes": rec.ReceivedBytes,
				"save_path":      rec.SavePath,
			},
		})

	case "Page.frameNavigated":
		if !hasTab {
			return
		}
		var p struct {
			Frame struct {
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
			} `json:"frame"`
		}
		if json.Unmarshal(params, &p) == nil && !inFrame && p.Frame.ParentID == "" && p.Frame.URL != "" {
			s.sessions.UpdateTabMeta(tab.ID, func(t *session.Tab) { t.URL = p.Frame.URL })
		}
		s.scheduleDOMMirrorSync(tab)

	case "DOM.documentUpdated", "DOM.childNodeInserted", "DOM.childNodeRemoved", "DOM.attributeModified", "DOM.characterDataModified":
		if hasTab {
			s.scheduleDOMMirrorSync(tab)
		}

	case "Target.targetInfoChanged":
		var p struct {
			TargetInfo struct {
				TargetID string `json:"targetId"`
				Title    string `json:"title"`
				URL      string `json:"url"`
			} `json:"targetInfo"`
		}
		if json.Unmarshal(params, &p) == nil {
			if tb, ok := s.sessions.LookupByTarget(p.TargetInfo.TargetID); ok {
				s.sessions.UpdateTabMeta(tb.ID, func(t *session.Tab) {
					if p.TargetInfo.Title != "" {
						t.Title = p.TargetInfo.Title
					}
					if p.TargetInfo.URL != "" {
						t.URL = p.TargetInfo.URL
					}
				})
			}
		}

	case "Network.requestWillBeSent":
		if !hasTab {
			return
		}
		var p struct {
			RequestID string `json:"requestId"`
			Type      string `json:"type"`
			Request   struct {
				URL     string            `json:"url"`
				Method  string            `json:"method"`
				Headers map[string]string `json:"headers"`
			} `json:"request"`
		}
		if json.Unmarshal(params, &p) == nil {
			rt := s.runtimeFor(tab.ID)
			rt.mu.Lock()
			rt.netLogs = append(rt.netLogs, netRequestEntry{
				RequestID: p.RequestID,
				URL:       p.Request.URL,
				Method:    p.Request.Method,
				Type:      p.Type,
				Headers:   p.Request.Headers,
				Timestamp: time.Now().UTC(),
				session:   sessionID,
			})
			if len(rt.netLogs) > 256 {
				rt.netLogs = rt.netLogs[len(rt.netLogs)-256:]
			}
			rt.mu.Unlock()
		}

	case "Network.responseReceived":
		if !hasTab {
			return
		}
		var p struct {
			RequestID string `json:"requestId"`
			Response  struct {
				Status     int    `json:"status"`
				StatusText string `json:"statusText"`
			} `json:"response"`
		}
		if json.Unmarshal(params, &p) == nil {
			rt := s.runtimeFor(tab.ID)
			rt.mu.Lock()
			for i := len(rt.netLogs) - 1; i >= 0; i-- {
				if rt.netLogs[i].RequestID == p.RequestID {
					rt.netLogs[i].Status = p.Response.Status
					rt.netLogs[i].StatusText = p.Response.StatusText
					break
				}
			}
			rt.mu.Unlock()
		}

	case "Network.loadingFailed":
		if !hasTab {
			return
		}
		var p struct {
			RequestID string `json:"requestId"`
			ErrorText string `json:"errorText"`
		}
		if json.Unmarshal(params, &p) == nil {
			rt := s.runtimeFor(tab.ID)
			rt.mu.Lock()
			for i := len(rt.netLogs) - 1; i >= 0; i-- {
				if rt.netLogs[i].RequestID == p.RequestID {
					rt.netLogs[i].FailedError = p.ErrorText
					break
				}
			}
			rt.mu.Unlock()
		}

	case "Log.entryAdded":
		if !hasTab {
			return
		}
		var p struct {
			Entry struct {
				Level  string `json:"level"`
				Text   string `json:"text"`
				Source string `json:"source"`
			} `json:"entry"`
		}
		if json.Unmarshal(params, &p) == nil {
			s.logConsole(tab.ID, p.Entry.Level, p.Entry.Text, p.Entry.Source)
		}

	case "Runtime.consoleAPICalled":
		if !hasTab {
			return
		}
		var p struct {
			Type string `json:"type"`
			Args []struct {
				Value       any    `json:"value"`
				Description string `json:"description"`
			} `json:"args"`
		}
		if json.Unmarshal(params, &p) == nil {
			parts := make([]string, 0, len(p.Args))
			for _, a := range p.Args {
				if a.Value != nil {
					parts = append(parts, fmt.Sprint(a.Value))
				} else if a.Description != "" {
					parts = append(parts, a.Description)
				}
			}
			s.logConsole(tab.ID, p.Type, strings.Join(parts, " "), "console-api")
		}

	case "Runtime.exceptionThrown":
		if !hasTab {
			return
		}
		var p struct {
			Details struct {
				Text      string `json:"text"`
				Exception struct {
					Value       any    `json:"value"`
					Description string `json:"description"`
				} `json:"exception"`
			} `json:"exceptionDetails"`
		}
		if json.Unmarshal(params, &p) == nil {
			text := p.Details.Text
			if d := p.Details.Exception.Description; d != "" {
				text += " " + d
			} else if v := p.Details.Exception.Value; v != nil {
				text += " " + fmt.Sprint(v)
			}
			s.logConsole(tab.ID, "error", text, "exception")
		}

	case "Tracing.dataCollected":
		var p struct {
			Value []json.RawMessage `json:"value"`
		}
		if json.Unmarshal(params, &p) == nil {
			rt := s.runtimeFor("browser")
			rt.mu.Lock()
			rt.tracingData = append(rt.tracingData, p.Value...)
			rt.mu.Unlock()
		}

	case "Tracing.tracingComplete":
		rt := s.runtimeFor("browser")
		rt.mu.Lock()
		if rt.tracingDone != nil {
			close(rt.tracingDone)
			rt.tracingDone = nil
		}
		rt.mu.Unlock()
	}
}

func (s *Server) logConsole(tabID, level, text, source string) {
	rt := s.runtimeFor(tabID)
	rt.mu.Lock()
	defer rt.mu.Unlock()
	rt.consoleLogs = append(rt.consoleLogs, consoleEntry{Level: level, Text: text, Source: source, Timestamp: time.Now().UTC()})
	if len(rt.consoleLogs) > 256 {
		rt.consoleLogs = rt.consoleLogs[len(rt.consoleLogs)-256:]
	}
}

func randomSessionID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (s *Server) getOrCreateHTTPSession(r *http.Request) (*mcpSession, bool) {
	sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
	if sid != "" {
		s.mu.RLock()
		ms := s.mcpSessions[sid]
		s.mu.RUnlock()
		if ms != nil {
			return ms, false
		}
	}
	agentID := strings.TrimSpace(r.Header.Get("X-Argentum-Agent-Id"))
	if agentID == "" {
		agentID = s.cfg.DefaultAgentID
	}
	sessKey := strings.TrimSpace(r.Header.Get("X-Argentum-Session-Key"))
	if sessKey == "" {
		sessKey = "default"
	}
	if sid == "" {
		sid = randomSessionID()
	}
	ms := &mcpSession{
		ID:           sid,
		AgentID:      agentID,
		SessionKey:   sessKey,
		IsAdmin:      strings.EqualFold(r.Header.Get("X-Argentum-Role"), "admin"),
		ResourceSubs: make(map[string]bool),
		SSECh:        make(chan RPCNotification, 128),
		Done:         make(chan struct{}),
	}
	s.mu.Lock()
	s.mcpSessions[sid] = ms
	s.mu.Unlock()
	return ms, true
}

func (s *Server) disconnectSession(ms *mcpSession) {
	if ms == nil {
		return
	}
	s.mu.Lock()
	delete(s.mcpSessions, ms.ID)
	s.mu.Unlock()
	ms.close()

	// Release held keys, locks, and on-demand streams only if no other active MCP session owns the same agent_id.
	s.mu.RLock()
	stillActive := false
	for _, other := range s.mcpSessions {
		if other.AgentID == ms.AgentID {
			stillActive = true
			break
		}
	}
	s.mu.RUnlock()

	if !stillActive {
		ownedTabs := s.sessions.CleanupAgent(ms.AgentID)
		for _, tid := range ownedTabs {
			s.clearTabDOMMirror(tid)
			s.forgetFrames(tid)
			if tb, err := s.sessions.GetTabForAgent(tid, ms.AgentID, true); err == nil {
				_, _ = s.input.ReleaseAllKeys(context.Background(), input.TabRef{
					TabID:        tb.ID,
					TargetID:     tb.TargetID,
					CDPSessionID: tb.SessionID,
				})
			}
		}
		s.media.StopAllForAgent(ms.AgentID)
	}
}

func (s *Server) handleMCPHTTP(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodDelete:
		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		s.mu.RLock()
		ms := s.mcpSessions[sid]
		s.mu.RUnlock()
		if ms != nil {
			s.disconnectSession(ms)
		}
		w.WriteHeader(http.StatusNoContent)
		return

	case http.MethodGet:
		sid := strings.TrimSpace(r.Header.Get("Mcp-Session-Id"))
		s.mu.RLock()
		ms := s.mcpSessions[sid]
		s.mu.RUnlock()
		if ms == nil {
			http.Error(w, "unknown Mcp-Session-Id", http.StatusNotFound)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Mcp-Session-Id", ms.ID)
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprintf(w, ": connected\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		for {
			select {
			case <-r.Context().Done():
				return
			case <-ms.Done:
				return
			case notif := <-ms.SSECh:
				b, err := json.Marshal(notif)
				if err != nil {
					continue
				}
				_, _ = fmt.Fprintf(w, "data: %s\n\n", b)
				if flusher != nil {
					flusher.Flush()
				}
			}
		}

	case http.MethodPost:
		body, err := io.ReadAll(io.LimitReader(r.Body, 16*1024*1024))
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		var req RPCRequest
		if err := json.Unmarshal(body, &req); err != nil {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_ = json.NewEncoder(w).Encode(RPCResponse{
				JSONRPC: "2.0",
				Error:   &RPCError{Code: -32700, Message: "parse error"},
			})
			return
		}
		ms, _ := s.getOrCreateHTTPSession(r)
		w.Header().Set("Mcp-Session-Id", ms.ID)

		if len(req.ID) == 0 || string(req.ID) == "null" {
			s.handleNotification(ms, req)
			w.WriteHeader(http.StatusAccepted)
			return
		}

		resp := s.handleRequest(r.Context(), ms, req)
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)

	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

// ServeStdio serves MCP JSON-RPC directly over r/w until EOF or ctx cancellation.
func (s *Server) ServeStdio(ctx context.Context, r io.Reader, w io.Writer, agentID, sessionKey string) error {
	if agentID == "" {
		agentID = s.cfg.DefaultAgentID
	}
	if sessionKey == "" {
		sessionKey = "default"
	}
	ms := &mcpSession{
		ID:           randomSessionID(),
		AgentID:      agentID,
		SessionKey:   sessionKey,
		ResourceSubs: make(map[string]bool),
		SSECh:        make(chan RPCNotification, 128),
		Done:         make(chan struct{}),
	}
	s.mu.Lock()
	s.mcpSessions[ms.ID] = ms
	s.mu.Unlock()
	defer s.disconnectSession(ms)

	var writeMu sync.Mutex
	writeLine := func(v any) error {
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		writeMu.Lock()
		defer writeMu.Unlock()
		_, err = w.Write(append(b, '\n'))
		return err
	}

	go func() {
		for {
			select {
			case <-ms.Done:
				return
			case <-ctx.Done():
				return
			case notif := <-ms.SSECh:
				_ = writeLine(notif)
			}
		}
	}()

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req RPCRequest
		if err := json.Unmarshal(line, &req); err != nil {
			_ = writeLine(RPCResponse{JSONRPC: "2.0", Error: &RPCError{Code: -32700, Message: "parse error"}})
			continue
		}
		if len(req.ID) == 0 || string(req.ID) == "null" {
			s.handleNotification(ms, req)
			continue
		}
		resp := s.handleRequest(ctx, ms, req)
		if err := writeLine(resp); err != nil {
			return err
		}
	}
	return scanner.Err()
}

func (s *Server) handleNotification(ms *mcpSession, req RPCRequest) {
	switch req.Method {
	case "notifications/initialized":
		// No-op acknowledgment.
	}
}

func (s *Server) handleRequest(ctx context.Context, ms *mcpSession, req RPCRequest) RPCResponse {
	switch req.Method {
	case "initialize":
		var p struct {
			Meta map[string]any `json:"_meta"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.Meta != nil {
			if aid, ok := p.Meta["agent_id"].(string); ok && strings.TrimSpace(aid) != "" {
				ms.AgentID = strings.TrimSpace(aid)
			}
			if sk, ok := p.Meta["session_key"].(string); ok && strings.TrimSpace(sk) != "" {
				ms.SessionKey = strings.TrimSpace(sk)
			}
			if role, ok := p.Meta["role"].(string); ok && strings.EqualFold(role, "admin") {
				ms.IsAdmin = true
			}
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities": map[string]any{
					"tools":     map[string]any{"listChanged": false},
					"resources": map[string]any{"subscribe": true, "listChanged": false},
					"subscriptions": map[string]any{
						"events": true,
					},
				},
				"serverInfo": map[string]any{
					"name":    "argentum-mcp",
					"version": "1.0.0",
				},
			},
		}

	case "ping":
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "tools/list":
		defs := make([]ToolDef, 0, len(s.tools))
		for _, te := range s.tools {
			defs = append(defs, te.Def)
		}
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"tools": defs}}

	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32602, Message: err.Error()}}
		}
		te, ok := s.toolMap[p.Name]
		if !ok {
			return RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32601, Message: fmt.Sprintf("unknown tool %q", p.Name)}}
		}
		res, err := te.Handler(ctx, ms, p.Arguments)
		if err != nil {
			return RPCResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Result: ToolCallResult{
					Content: []ContentBlock{{Type: "text", Text: err.Error()}},
					IsError: true,
				},
			}
		}
		s.attachPendingSummary(ms, &res)
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: res}

	case "resources/list":
		resources := []ResourceDef{
			{URI: "argentum://tabs", Name: "Tabs", Description: "Tabs visible to current agent", MimeType: "application/json"},
			{URI: "argentum://sessions", Name: "Sessions", Description: "Active isolated agent sessions", MimeType: "application/json"},
			{URI: "argentum://events/pending", Name: "Pending Events", Description: "Unresolved dialogs, file choosers, permissions, and auth prompts", MimeType: "application/json"},
			{URI: "argentum://downloads", Name: "Downloads", Description: "Downloads tracked for current agent", MimeType: "application/json"},
		}
		for _, tb := range s.sessions.ListTabs(ms.AgentID, "", ms.IsAdmin) {
			rt := s.runtimeFor(tb.ID)
			rt.mu.Lock()
			hasMirror := rt.domMirrorPath != ""
			rt.mu.Unlock()
			if hasMirror {
				resources = append(resources, ResourceDef{
					URI:         "argentum://tabs/" + tb.ID + "/dom.xml",
					Name:        "DOM XML (" + tb.ID + ")",
					Description: "Read-only indented XML DOM mirror for tab " + tb.ID,
					MimeType:    "application/xml",
				})
			}
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result:  map[string]any{"resources": resources},
		}

	case "resources/read":
		var p struct {
			URI string `json:"uri"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32602, Message: err.Error()}}
		}
		txt, mimeType, err := s.readResource(ctx, ms, p.URI)
		if err != nil {
			return RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32002, Message: err.Error()}}
		}
		return RPCResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"contents": []ResourceContent{{URI: p.URI, MimeType: mimeType, Text: txt}},
			},
		}

	case "resources/subscribe":
		var p struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.URI != "" {
			ms.ResourceSubs[p.URI] = true
		}
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "resources/unsubscribe":
		var p struct {
			URI string `json:"uri"`
		}
		if json.Unmarshal(req.Params, &p) == nil && p.URI != "" {
			delete(ms.ResourceSubs, p.URI)
		}
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}

	case "subscriptions/listen":
		var p struct {
			Events                bool     `json:"events"`
			ResourceSubscriptions []string `json:"resourceSubscriptions"`
		}
		_ = json.Unmarshal(req.Params, &p)
		ms.ListenEvents = true
		for _, uri := range p.ResourceSubscriptions {
			ms.ResourceSubs[uri] = true
		}
		s.pushNotif(ms, RPCNotification{
			JSONRPC: "2.0",
			Method:  "notifications/subscriptions/acknowledged",
			Params: map[string]any{
				"events":                true,
				"resourceSubscriptions": p.ResourceSubscriptions,
			},
		})
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{"acknowledged": true}}

	default:
		return RPCResponse{JSONRPC: "2.0", ID: req.ID, Error: &RPCError{Code: -32601, Message: fmt.Sprintf("method %q not found", req.Method)}}
	}
}

func (s *Server) attachPendingSummary(ms *mcpSession, res *ToolCallResult) {
	if res == nil {
		return
	}
	scopeAgent := ms.AgentID
	if ms.IsAdmin {
		scopeAgent = "*"
	}
	pending := s.events.Pending(scopeAgent, ms.SessionKey)
	if len(pending) == 0 {
		return
	}
	b, err := json.Marshal(pending)
	if err != nil {
		return
	}
	res.Content = append(res.Content, ContentBlock{
		Type: "text",
		Text: "pending_events: " + string(b),
	})
}

func (s *Server) readResource(ctx context.Context, ms *mcpSession, uri string) (string, string, error) {
	if strings.HasPrefix(uri, "argentum://tabs/") && strings.HasSuffix(uri, "/dom.xml") {
		tabID := strings.TrimSuffix(strings.TrimPrefix(uri, "argentum://tabs/"), "/dom.xml")
		tab, err := s.sessions.GetTabForAgent(tabID, ms.AgentID, ms.IsAdmin)
		if err != nil {
			return "", "", err
		}
		rt := s.runtimeFor(tab.ID)
		rt.mu.Lock()
		existingPath := rt.domMirrorPath
		rt.mu.Unlock()
		if existingPath != "" {
			if b, rerr := os.ReadFile(existingPath); rerr == nil {
				return string(b), "application/xml", nil
			}
		}
		_, xmlText, err := s.syncTabDOMMirror(ctx, tab, true, nil)
		if err != nil {
			return "", "", err
		}
		return xmlText, "application/xml", nil
	}

	agent := ms.AgentID
	if ms.IsAdmin {
		agent = "*"
	}
	var v any
	switch uri {
	case "argentum://tabs":
		v = s.sessions.ListTabs(ms.AgentID, "", ms.IsAdmin)
	case "argentum://sessions":
		v = s.sessions.ListSessions(ms.AgentID, ms.IsAdmin)
	case "argentum://events/pending":
		v = s.events.Pending(agent, ms.SessionKey)
	case "argentum://downloads":
		v = s.events.ListDownloads(agent)
	default:
		return "", "", fmt.Errorf("unknown resource %q", uri)
	}
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return "", "", err
	}
	return string(b), "application/json", nil
}

func (s *Server) syncTabDOMMirror(ctx context.Context, tab *session.Tab, prune bool, live *bool) (map[string]any, string, error) {
	var rootNode dommirror.CDPNode
	if s.browser != nil {
		raw, err := s.browser.Send(ctx, tab.SessionID, "DOM.getDocument", map[string]any{
			"depth":  -1,
			"pierce": true,
		})
		if err != nil {
			return nil, "", fmt.Errorf("DOM.getDocument: %w", err)
		}
		var doc struct {
			Root dommirror.CDPNode `json:"root"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			return nil, "", err
		}
		rootNode = doc.Root
		s.expandFrames(ctx, tab.SessionID, &rootNode)
	} else {
		rootNode = dommirror.CDPNode{
			NodeType: 9,
			Children: []dommirror.CDPNode{{NodeType: 1, LocalName: "html", BackendNodeID: 1}},
		}
	}

	rt := s.runtimeFor(tab.ID)
	rt.mu.Lock()
	rev := rt.domMirrorRev + 1
	if live != nil {
		rt.domMirrorLive = *live
	}
	liveState := rt.domMirrorLive
	rt.domMirrorPrune = prune
	rt.mu.Unlock()

	res := dommirror.SerializeXML(rootNode, dommirror.SerializeOptions{
		TabID:    tab.ID,
		URL:      tab.URL,
		Revision: rev,
		Prune:    prune,
	})
	path, err := dommirror.WriteReadOnlyFile(s.domMirrorDir, tab.ID, res.XML)
	if err != nil {
		return nil, "", err
	}

	rt.mu.Lock()
	if rt.refs == nil {
		rt.refs = make(map[string]nodeRef)
	}
	for k := range rt.refs {
		if strings.HasPrefix(k, "d") {
			delete(rt.refs, k)
		}
	}
	for k, v := range res.Refs {
		rt.refs[k] = nodeRef{backendID: v, session: firstNonEmpty(res.RefSessions[k], tab.SessionID)}
	}
	rt.domMirrorPath = path
	rt.domMirrorRev = rev
	rt.mu.Unlock()

	uri := "argentum://tabs/" + tab.ID + "/dom.xml"
	s.notifyResourceUpdated(uri)

	return map[string]any{
		"tab_id":   tab.ID,
		"path":     path,
		"uri":      uri,
		"revision": rev,
		"lines":    res.Lines,
		"bytes":    res.Bytes,
		"refs":     len(res.Refs),
		"live":     liveState,
		"prune":    prune,
		"readonly": true,
	}, string(res.XML), nil
}

func (s *Server) scheduleDOMMirrorSync(tab *session.Tab) {
	if tab == nil {
		return
	}
	rt := s.runtimeFor(tab.ID)
	rt.mu.Lock()
	if !rt.domMirrorLive {
		rt.mu.Unlock()
		return
	}
	prune := rt.domMirrorPrune
	if rt.domMirrorTimer != nil {
		rt.domMirrorTimer.Stop()
	}
	rt.domMirrorTimer = time.AfterFunc(200*time.Millisecond, func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _, _ = s.syncTabDOMMirror(ctx, tab, prune, nil)
	})
	rt.mu.Unlock()
}

func (s *Server) notifyResourceUpdated(uri string) {
	s.mu.RLock()
	targets := make([]*mcpSession, 0, len(s.mcpSessions))
	for _, ms := range s.mcpSessions {
		if ms.ResourceSubs[uri] {
			targets = append(targets, ms)
		}
	}
	s.mu.RUnlock()
	for _, ms := range targets {
		s.pushNotif(ms, RPCNotification{
			JSONRPC: "2.0",
			Method:  "notifications/resources/updated",
			Params:  map[string]any{"uri": uri},
		})
	}
}

func (s *Server) clearTabDOMMirror(tabID string) string {
	s.mu.RLock()
	rt, ok := s.tabRuntime[tabID]
	s.mu.RUnlock()
	if !ok || rt == nil {
		return ""
	}
	rt.mu.Lock()
	if rt.domMirrorTimer != nil {
		rt.domMirrorTimer.Stop()
		rt.domMirrorTimer = nil
	}
	path := rt.domMirrorPath
	rt.domMirrorPath = ""
	rt.domMirrorLive = false
	for k := range rt.refs {
		if strings.HasPrefix(k, "d") {
			delete(rt.refs, k)
		}
	}
	rt.mu.Unlock()
	if path != "" {
		_ = dommirror.RemoveReadOnlyFile(path)
	}
	return path
}

func (s *Server) clearAllDOMMirrors() {
	s.mu.RLock()
	ids := make([]string, 0, len(s.tabRuntime))
	for id := range s.tabRuntime {
		ids = append(ids, id)
	}
	s.mu.RUnlock()
	for _, id := range ids {
		s.clearTabDOMMirror(id)
	}
	if s.domMirrorDir != "" {
		if s.ownsDOMMirrorDir {
			_ = os.RemoveAll(s.domMirrorDir)
		} else {
			_ = os.Remove(s.domMirrorDir)
		}
	}
}

// --- Adapter implementations for input.Dispatcher & media.Backend ---

type serverInputDispatcher struct {
	s *Server
}

func (d *serverInputDispatcher) SendCDP(ctx context.Context, cdpSessionID, method string, params any) (json.RawMessage, error) {
	if d.s.browser == nil {
		return json.RawMessage(`{}`), nil
	}
	return d.s.browser.Send(ctx, cdpSessionID, method, params)
}

func (d *serverInputDispatcher) SubscribeCDPEvents(fn func(method, sessionID string, params json.RawMessage)) func() {
	if d.s.browser == nil {
		return func() {}
	}
	return d.s.browser.AddEventHandler(fn)
}

func (d *serverInputDispatcher) RelativeMouseMove(ctx context.Context, targetID string, dx, dy float64) error {
	if d.s.ctrl != nil && d.s.ctrl.Available() {
		return d.s.ctrl.DispatchRelativeMouseMove(ctx, targetID, dx, dy)
	}
	if d.s.browser == nil {
		return nil
	}
	tb, ok := d.s.sessions.LookupByTarget(targetID)
	if !ok {
		return errors.New("target not found for relative mouse move")
	}
	// Fallback when ControlBridge C++ patch is not yet loaded: dispatch synthetic mousemove with movementX/Y in page world.
	_, err := d.s.browser.Send(ctx, tb.SessionID, "Runtime.evaluate", map[string]any{
		"expression": fmt.Sprintf(`(() => {
			const target = document.pointerLockElement || document.querySelector('canvas') || document.body;
			if (!target) return false;
			target.dispatchEvent(new MouseEvent('mousemove', { bubbles: true, cancelable: true, movementX: %v, movementY: %v }));
			return true;
		})()`, dx, dy),
		"returnByValue": true,
	})
	return err
}

type serverMediaBackend struct {
	s *Server
}

func (b *serverMediaBackend) SendCDP(ctx context.Context, cdpSessionID, method string, params any) (json.RawMessage, error) {
	if b.s.browser == nil {
		return json.RawMessage(`{}`), nil
	}
	return b.s.browser.Send(ctx, cdpSessionID, method, params)
}

func (b *serverMediaBackend) SubscribeCDPEvents(fn func(method, sessionID string, params json.RawMessage)) func() {
	if b.s.browser == nil {
		return func() {}
	}
	return b.s.browser.AddEventHandler(fn)
}

func (b *serverMediaBackend) HasControlBridge() bool {
	return b.s.ctrl != nil && b.s.ctrl.Available()
}

func (b *serverMediaBackend) StartNativeVideo(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	if b.s.ctrl == nil {
		return nil, control.ErrUnavailable
	}
	return b.s.ctrl.StartVideoCapture(ctx, params)
}

func (b *serverMediaBackend) ConfigureNativeVideo(ctx context.Context, params map[string]any) error {
	if b.s.ctrl == nil {
		return control.ErrUnavailable
	}
	return b.s.ctrl.ConfigureVideoCapture(ctx, params)
}

func (b *serverMediaBackend) StopNativeVideo(ctx context.Context, streamID string) error {
	if b.s.ctrl == nil {
		return control.ErrUnavailable
	}
	return b.s.ctrl.StopVideoCapture(ctx, streamID)
}

func (b *serverMediaBackend) StartNativeAudio(ctx context.Context, params map[string]any) (json.RawMessage, error) {
	if b.s.ctrl == nil {
		return nil, control.ErrUnavailable
	}
	return b.s.ctrl.StartAudioLoopback(ctx, params)
}

func (b *serverMediaBackend) StopNativeAudio(ctx context.Context, streamID string) error {
	if b.s.ctrl == nil {
		return control.ErrUnavailable
	}
	return b.s.ctrl.StopAudioLoopback(ctx, streamID)
}

func (b *serverMediaBackend) NativeCapturerCounts(ctx context.Context) (int, int, error) {
	if b.s.ctrl == nil || !b.s.ctrl.Available() {
		return 0, 0, control.ErrUnavailable
	}
	st, err := b.s.ctrl.ActiveCapturerStats(ctx)
	return st.VideoCapturers, st.AudioCapturers, err
}
