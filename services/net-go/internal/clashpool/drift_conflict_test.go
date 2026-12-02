package clashpool

import (
	"errors"
	"slices"
	"testing"
)

// driftTo reports a successful probe that moves nodeID to exitIP, which pauses it until confirmed.
func driftTo(t *testing.T, mgr *Manager, nodeID, exitIP string) {
	t.Helper()
	if err := mgr.ReportProbe(nodeID, exitIP, 30, true); err != nil {
		t.Fatalf("ReportProbe(%s): %v", nodeID, err)
	}
	if n, _ := mgr.GetNode(nodeID); !n.DriftUnconfirmed || n.ExitIP != exitIP {
		t.Fatalf("node %s after drift = %+v", nodeID, n)
	}
}

func mustBind(t *testing.T, mgr *Manager, accountID, nodeID string) {
	t.Helper()
	if err := mgr.BindAccount(accountID, nodeID, false); err != nil {
		t.Fatalf("bind %s -> %s: %v", accountID, nodeID, err)
	}
}

func mustReserve(t *testing.T, mgr *Manager, accountID, nodeID string) {
	t.Helper()
	mustBind(t, mgr, accountID, nodeID)
	if err := mgr.ReserveExclusive(nodeID, accountID); err != nil {
		t.Fatalf("reserve %s for %s: %v", nodeID, accountID, err)
	}
}

func wantExitConflict(t *testing.T, err error, reason error) *ExitConflictError {
	t.Helper()
	var conflict *ExitConflictError
	if !errors.Is(err, reason) || !errors.As(err, &conflict) {
		t.Fatalf("want *ExitConflictError(%v), got %v", reason, err)
	}
	return conflict
}

// assertStillPaused checks that a refused confirmation leaves the node fail-closed.
func assertStillPaused(t *testing.T, mgr *Manager, nodeID, accountID string) {
	t.Helper()
	if n, _ := mgr.GetNode(nodeID); !n.DriftUnconfirmed || n.Health != HealthCircuitOpen {
		t.Fatalf("refused drift must keep node %s paused, got %+v", nodeID, n)
	}
	if _, err := mgr.ResolveDialTarget(accountID); !errors.Is(err, ErrExitCircuitOpen) {
		t.Fatalf("account %s on a paused node must fail closed, got %v", accountID, err)
	}
}

func TestConfirmDriftRefusesAnExitAnotherVMSlotHolds(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1,
		seedHealthyNode("vm", "sub-1", "203.0.113.40", 20001),
		seedHealthyNode("b", "sub-1", "203.0.113.41", 20002),
	)
	mustReserve(t, mgr, "acc-vm", "vm")
	mustBind(t, mgr, "acc-b", "b")
	driftTo(t, mgr, "b", "203.0.113.40")

	conflict := wantExitConflict(t, mgr.ConfirmExitDrift("b"), ErrExitReserved)
	if conflict.Code() != "exit_reserved" || conflict.NodeID != "b" || conflict.ExitIP != "203.0.113.40" ||
		conflict.Holder != "acc-vm" || !slices.Equal(conflict.Accounts, []string{"acc-b"}) {
		t.Fatalf("conflict = %+v", conflict)
	}
	assertStillPaused(t, mgr, "b", "acc-b")

	// Once the account moves away the empty node may take the new exit, and new bindings on it
	// stay refused while the VM slot holds that IP.
	mgr.UnbindAccount("acc-b")
	if err := mgr.ConfirmExitDrift("b"); err != nil {
		t.Fatalf("confirm the emptied node: %v", err)
	}
	if err := mgr.BindAccount("acc-b", "b", false); !errors.Is(err, ErrExitReserved) {
		t.Fatalf("bind onto the reserved exit: want ErrExitReserved, got %v", err)
	}
}

func TestConfirmDriftRefusesTwoVMSlotsOnOneExit(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1,
		seedHealthyNode("vm1", "sub-1", "203.0.113.42", 20001),
		seedHealthyNode("vm2", "sub-1", "203.0.113.43", 20002),
	)
	mustReserve(t, mgr, "acc-1", "vm1")
	mustReserve(t, mgr, "acc-2", "vm2")
	driftTo(t, mgr, "vm2", "203.0.113.42")

	conflict := wantExitConflict(t, mgr.ConfirmExitDrift("vm2"), ErrExitReserved)
	if conflict.Holder != "acc-1" || !slices.Equal(conflict.Accounts, []string{"acc-2"}) {
		t.Fatalf("conflict = %+v", conflict)
	}
	assertStillPaused(t, mgr, "vm2", "acc-2")
}

func TestConfirmDriftRefusesSharingTheNodesOwnVMSlotExit(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1,
		seedHealthyNode("vm", "sub-1", "203.0.113.50", 20001),
		seedHealthyNode("c", "sub-1", "203.0.113.51", 20002),
	)
	if _, err := mgr.SetNodeCapacity("c", UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	mustReserve(t, mgr, "acc-vm", "vm")
	mustBind(t, mgr, "acc-c2", "c")
	mustBind(t, mgr, "acc-c1", "c")
	if err := mgr.BindAccount("acc-c1-shadow", "c", true); err != nil {
		t.Fatalf("bind shadow: %v", err)
	}
	driftTo(t, mgr, "vm", "203.0.113.51")

	conflict := wantExitConflict(t, mgr.ConfirmExitDrift("vm"), ErrExitShared)
	if conflict.Code() != "exit_shared" || conflict.Holder != "acc-vm" ||
		!slices.Equal(conflict.Accounts, []string{"acc-c1", "acc-c2"}) {
		t.Fatalf("conflict = %+v (shadow followers must not be listed)", conflict)
	}
	assertStillPaused(t, mgr, "vm", "acc-vm")
}

func TestConfirmDriftRefusesOverbookingTheNewExit(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1,
		seedHealthyNode("a", "sub-1", "203.0.113.60", 20001),
		seedHealthyNode("b", "sub-1", "203.0.113.61", 20002),
	)
	mustBind(t, mgr, "acc-a", "a")
	mustBind(t, mgr, "acc-b", "b")
	driftTo(t, mgr, "b", "203.0.113.60")

	conflict := wantExitConflict(t, mgr.ConfirmExitDrift("b"), ErrExitCapacityExceeded)
	if conflict.Code() != "exit_capacity_exceeded" || conflict.Occupied != 2 || conflict.Limit != 1 ||
		conflict.LimitNodeID != "b" || !slices.Equal(conflict.Accounts, []string{"acc-a", "acc-b"}) {
		t.Fatalf("conflict = %+v", conflict)
	}
	assertStillPaused(t, mgr, "b", "acc-b")

	// Raising b's cap is not enough: a still allows a single account on the shared IP.
	if _, err := mgr.SetNodeCapacity("b", 2); err != nil {
		t.Fatalf("SetNodeCapacity(b): %v", err)
	}
	conflict = wantExitConflict(t, mgr.ConfirmExitDrift("b"), ErrExitCapacityExceeded)
	if conflict.Limit != 1 || conflict.LimitNodeID != "a" {
		t.Fatalf("tightest cap must come from a, got %+v", conflict)
	}

	if _, err := mgr.SetNodeCapacity("a", UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity(a): %v", err)
	}
	if err := mgr.ConfirmExitDrift("b"); err != nil {
		t.Fatalf("confirm once the exit has room: %v", err)
	}
	for _, acc := range []string{"acc-a", "acc-b"} {
		if _, err := mgr.ResolveDialTarget(acc); err != nil {
			t.Fatalf("ResolveDialTarget(%s) after confirm: %v", acc, err)
		}
	}
}

func TestConfirmDriftIgnoresShadowsAndTheNodesOwnLoad(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1,
		seedHealthyNode("a", "sub-1", "203.0.113.70", 20001),
		seedHealthyNode("b", "sub-1", "203.0.113.71", 20002),
		seedHealthyNode("c", "sub-1", "203.0.113.72", 20003),
	)
	mustBind(t, mgr, "acc-a", "a")
	// b only carries a shadow follower, which shares its parent's exit and never counts.
	if err := mgr.BindAccount("acc-a-shadow", "b", true); err != nil {
		t.Fatalf("bind shadow: %v", err)
	}
	driftTo(t, mgr, "b", "203.0.113.70")
	if err := mgr.ConfirmExitDrift("b"); err != nil {
		t.Fatalf("shadow-only node: %v", err)
	}

	// c carries more accounts than the default cap (restored after the default was lowered);
	// moving to an exit no other node uses merges nothing, so the new exit is accepted.
	for _, acc := range []string{"acc-c1", "acc-c2", "acc-c3"} {
		mgr.RestoreBinding(AccountBindingRecord{AccountID: acc, NodeID: "c", BoundExitIP: "203.0.113.72"})
	}
	driftTo(t, mgr, "c", "203.0.113.73")
	if err := mgr.ConfirmExitDrift("c"); err != nil {
		t.Fatalf("own load only: %v", err)
	}
	if _, err := mgr.ResolveDialTarget("acc-c2"); err != nil {
		t.Fatalf("ResolveDialTarget after confirm: %v", err)
	}
}
