package session

import (
	"context"
	"errors"
	"testing"
	"time"
)

func TestManagerIsolationLocksTransferAndQuotas(t *testing.T) {
	ctx := context.Background()
	m := NewManager(nil, nil, Quotas{
		MaxSessions:     10,
		MaxTabsPerAgent: 2,
		MaxTotalTabs:    4,
	})

	tA1, err := m.CreateTab(ctx, "agent-a", "task-1", "https://example.com")
	if err != nil {
		t.Fatalf("CreateTab A1: %v", err)
	}
	tA2, err := m.CreateTab(ctx, "agent-a", "task-1", "https://example.org")
	if err != nil {
		t.Fatalf("CreateTab A2: %v", err)
	}
	if _, err := m.CreateTab(ctx, "agent-a", "task-2", "https://example.net"); !errors.Is(err, ErrQuotaExceeded) {
		t.Fatalf("expected ErrQuotaExceeded for agent-a 3rd tab, got %v", err)
	}

	tB1, err := m.CreateTab(ctx, "agent-b", "task-1", "https://other.test")
	if err != nil {
		t.Fatalf("CreateTab B1: %v", err)
	}
	if tA1.BrowserContextID == tB1.BrowserContextID {
		t.Fatal("agent-a and agent-b must have distinct BrowserContextIDs")
	}

	// Tenant isolation.
	if _, err := m.GetTabForAgent(tA1.ID, "agent-b", false); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied for cross-agent access, got %v", err)
	}
	if _, err := m.GetTabForAgent(tA1.ID, "agent-b", true); err != nil {
		t.Fatalf("expected admin access to succeed, got %v", err)
	}

	// Exclusive lock & unlock.
	if _, err := m.LockTab(tA2.ID, "agent-b", false, time.Second); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on lock by non-owner, got %v", err)
	}
	if _, err := m.LockTab(tA2.ID, "agent-a", false, time.Second); err != nil {
		t.Fatalf("LockTab: %v", err)
	}
	if err := m.UnlockTab(tA2.ID, "agent-b", false); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on unlock by non-owner, got %v", err)
	}
	if _, err := m.LockTab(tA2.ID, "admin", true, time.Second); !errors.Is(err, ErrTabLocked) {
		t.Fatalf("expected ErrTabLocked while agent-a holds the lock, got %v", err)
	}
	if err := m.UnlockTab(tA2.ID, "agent-a", false); err != nil {
		t.Fatalf("UnlockTab owner: %v", err)
	}

	// Transfer tab. A refused transfer must not create a session for the recipient.
	if _, err := m.TransferTab(ctx, tA1.ID, "agent-b", "agent-c", "", false); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("expected ErrAccessDenied on transfer by non-owner, got %v", err)
	}
	if got := m.ListSessions("agent-c", false); len(got) != 0 {
		t.Fatalf("refused transfer created sessions for agent-c: %+v", got)
	}
	if _, err := m.TransferTab(ctx, tA1.ID, "agent-a", "agent-b", "handoff", false); err != nil {
		t.Fatalf("TransferTab: %v", err)
	}
	if _, err := m.GetTabForAgent(tA1.ID, "agent-b", false); err != nil {
		t.Fatalf("agent-b should own transferred tab: %v", err)
	}
	if _, err := m.GetTabForAgent(tA1.ID, "agent-a", false); !errors.Is(err, ErrAccessDenied) {
		t.Fatalf("agent-a should lose access after transfer, got %v", err)
	}

	closed, err := m.CloseSession(ctx, "agent-b", "")
	if err != nil || len(closed) != 2 {
		t.Fatalf("expected 2 closed tabs for agent-b, got %v (%v)", closed, err)
	}
}

func TestManagerSharedWindowDefaultAndOverrides(t *testing.T) {
	ctx := context.Background()
	m := NewManager(nil, nil, DefaultQuotas())

	// First agent defaults to shared main window (empty BrowserContextID).
	ac1, _, err := m.EnsureSession(ctx, "agent-1", "task-1", "", "")
	if err != nil {
		t.Fatalf("EnsureSession agent-1: %v", err)
	}
	if ac1.Isolated || ac1.BrowserContextID != "" {
		t.Fatalf("expected agent-1 to default to shared window, got %+v", ac1)
	}

	// Second distinct agent auto-isolates for multi-agent cookie/storage isolation.
	ac2, _, err := m.EnsureSession(ctx, "agent-2", "task-1", "", "")
	if err != nil {
		t.Fatalf("EnsureSession agent-2: %v", err)
	}
	if !ac2.Isolated || ac2.BrowserContextID == "" {
		t.Fatalf("expected agent-2 to auto-isolate, got %+v", ac2)
	}

	// Explicit isolated=false forces shared window even for another agent.
	f := false
	ac3, _, err := m.EnsureSessionWithIsolation(ctx, "agent-3", "task-1", "", "", &f)
	if err != nil {
		t.Fatalf("EnsureSession agent-3 shared override: %v", err)
	}
	if ac3.Isolated || ac3.BrowserContextID != "" {
		t.Fatalf("expected explicit isolated=false to share window, got %+v", ac3)
	}

	// Closing shared owner releases slot so a subsequent default agent can reuse shared window.
	if _, err := m.CloseSession(ctx, "agent-1", ""); err != nil {
		t.Fatalf("CloseSession agent-1: %v", err)
	}
	ac4, _, err := m.EnsureSession(ctx, "agent-4", "task-1", "", "")
	if err != nil {
		t.Fatalf("EnsureSession agent-4: %v", err)
	}
	if ac4.Isolated || ac4.BrowserContextID != "" {
		t.Fatalf("expected agent-4 to claim released shared window, got %+v", ac4)
	}

	// Explicit IsolatedByDefault (e.g. --mcp-isolated) isolates even the first agent.
	mIso := NewManager(nil, nil, DefaultQuotas())
	mIso.SetDefaultSharedWindow(false)
	acIso, _, err := mIso.EnsureSession(ctx, "agent-iso", "task-1", "", "")
	if err != nil {
		t.Fatalf("EnsureSession isolated default: %v", err)
	}
	if !acIso.Isolated || acIso.BrowserContextID == "" {
		t.Fatalf("expected isolated=true when defaultSharedWindow=false, got %+v", acIso)
	}
}
