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
	if _, err := m.LockTab(tA2.ID, "agent-a", time.Second); err != nil {
		t.Fatalf("LockTab: %v", err)
	}
	if err := m.UnlockTab(tA2.ID, "agent-b", false); !errors.Is(err, ErrTabLocked) {
		t.Fatalf("expected ErrTabLocked on unlock by non-owner, got %v", err)
	}
	if err := m.UnlockTab(tA2.ID, "agent-a", false); err != nil {
		t.Fatalf("UnlockTab owner: %v", err)
	}

	// Transfer tab.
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
