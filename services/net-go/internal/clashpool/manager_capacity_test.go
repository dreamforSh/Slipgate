package clashpool

import (
	"errors"
	"fmt"
	"testing"
	"time"
)

func syncedManager(t *testing.T, defaultCap int, nodes ...Node) *Manager {
	t.Helper()
	mgr := NewManager(20000, 24999, defaultCap)
	if _, err := mgr.SyncNodes("sub-1", nodes, false); err != nil {
		t.Fatalf("SyncNodes failed: %v", err)
	}
	return mgr
}

func TestNodeCapacityAllowsSeveralAccountsUpToTheCap(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1, seedHealthyNode("n1", "sub-1", "203.0.113.20", 20001))

	if _, err := mgr.SetNodeCapacity("n1", 3); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	for i := 1; i <= 3; i++ {
		if err := mgr.BindAccount(fmt.Sprintf("acc-%d", i), "n1", false); err != nil {
			t.Fatalf("bind %d: %v", i, err)
		}
	}
	if err := mgr.BindAccount("acc-4", "n1", false); !errors.Is(err, ErrExitCapacityExceeded) {
		t.Fatalf("4th account on a cap-3 node: want ErrExitCapacityExceeded, got %v", err)
	}
	// Rebinding an account already on the node never counts it twice.
	if err := mgr.BindAccount("acc-2", "n1", false); err != nil {
		t.Fatalf("rebind on a full node: %v", err)
	}
	// Shadow followers stay outside the cap.
	if err := mgr.BindAccount("acc-1-shadow", "n1", true); err != nil {
		t.Fatalf("shadow on a full node: %v", err)
	}

	info := mgr.Capacity()["n1"]
	if info.Limit != 3 || info.ExitAccounts != 3 || info.FreeSlots != 0 || info.Bound != 4 {
		t.Fatalf("capacity info = %+v", info)
	}
}

func TestUnlimitedNodeTakesAnyNumberOfAccounts(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1, seedHealthyNode("n1", "sub-1", "203.0.113.21", 20001))
	if _, err := mgr.SetNodeCapacity("n1", UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	for i := 0; i < 25; i++ {
		if err := mgr.BindAccount(fmt.Sprintf("acc-%d", i), "n1", false); err != nil {
			t.Fatalf("bind %d: %v", i, err)
		}
	}
	info := mgr.Capacity()["n1"]
	if info.Limit != 0 || info.FreeSlots != -1 || info.ExitAccounts != 25 {
		t.Fatalf("unlimited capacity info = %+v", info)
	}
}

func TestCapacityCountsEveryNodeSharingTheExitIP(t *testing.T) {
	t.Parallel()
	// n1 and n2 egress through the same IP; n3 has its own.
	mgr := syncedManager(t, 1,
		seedHealthyNode("n1", "sub-1", "203.0.113.30", 20001),
		seedHealthyNode("n2", "sub-1", "203.0.113.30", 20002),
		seedHealthyNode("n3", "sub-1", "203.0.113.31", 20003),
	)
	if _, err := mgr.SetNodeCapacity("n1", UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	if err := mgr.BindAccount("acc-1", "n1", false); err != nil {
		t.Fatalf("bind acc-1: %v", err)
	}
	if err := mgr.BindAccount("acc-2", "n1", false); err != nil {
		t.Fatalf("bind acc-2: %v", err)
	}
	// n2 keeps the default cap of 1: its IP already carries two accounts through n1.
	if err := mgr.BindAccount("acc-3", "n2", false); !errors.Is(err, ErrExitCapacityExceeded) {
		t.Fatalf("bind on the capped sibling: want ErrExitCapacityExceeded, got %v", err)
	}
	if free := mgr.Capacity()["n2"].FreeSlots; free != 0 {
		t.Fatalf("n2 free slots = %d, want 0", free)
	}
	// The other exit IP is unaffected.
	if err := mgr.BindAccount("acc-3", "n3", false); err != nil {
		t.Fatalf("bind on another IP: %v", err)
	}

	// The reverse: a capped node in use keeps an unlimited sibling from adding accounts on the IP.
	mgr2 := syncedManager(t, 1,
		seedHealthyNode("a", "sub-1", "198.51.100.40", 20001),
		seedHealthyNode("b", "sub-1", "198.51.100.40", 20002),
	)
	if _, err := mgr2.SetNodeCapacity("b", UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	if err := mgr2.BindAccount("acc-1", "a", false); err != nil {
		t.Fatalf("bind on a: %v", err)
	}
	if err := mgr2.BindAccount("acc-2", "b", false); !errors.Is(err, ErrExitCapacityExceeded) {
		t.Fatalf("unlimited sibling of an in-use cap-1 node: want ErrExitCapacityExceeded, got %v", err)
	}
}

func TestSetNodeCapacityRefusesCapsBelowOccupancy(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1, seedHealthyNode("n1", "sub-1", "203.0.113.50", 20001))
	if _, err := mgr.SetNodeCapacity("n1", 4); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := mgr.BindAccount(fmt.Sprintf("acc-%d", i), "n1", false); err != nil {
			t.Fatalf("bind %d: %v", i, err)
		}
	}
	if _, err := mgr.SetNodeCapacity("n1", 2); !errors.Is(err, ErrCapacityBelowOccupancy) {
		t.Fatalf("cap 2 under 3 accounts: want ErrCapacityBelowOccupancy, got %v", err)
	}
	// Back to the pool default (1) is refused too; 3 is fine.
	if _, err := mgr.SetNodeCapacity("n1", 0); !errors.Is(err, ErrCapacityBelowOccupancy) {
		t.Fatalf("default cap under 3 accounts: want ErrCapacityBelowOccupancy, got %v", err)
	}
	if _, err := mgr.SetNodeCapacity("n1", 3); err != nil {
		t.Fatalf("cap equal to occupancy: %v", err)
	}
	for _, bad := range []int{-2, MaxNodeAccounts + 1} {
		if _, err := mgr.SetNodeCapacity("n1", bad); !errors.Is(err, ErrInvalidCapacity) {
			t.Fatalf("cap %d: want ErrInvalidCapacity, got %v", bad, err)
		}
	}
	if _, err := mgr.SetNodeCapacity("missing", 2); !errors.Is(err, ErrNodeNotFound) {
		t.Fatalf("missing node: want ErrNodeNotFound, got %v", err)
	}
}

func TestHiddenNodeRefusesNewBindingsButKeepsRouting(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 5, seedHealthyNode("n1", "sub-1", "203.0.113.60", 20001))
	if err := mgr.BindAccount("acc-1", "n1", false); err != nil {
		t.Fatalf("bind: %v", err)
	}
	if _, err := mgr.SetNodeHidden("n1", true); err != nil {
		t.Fatalf("SetNodeHidden: %v", err)
	}
	if _, err := mgr.ResolveDialTarget("acc-1"); err != nil {
		t.Fatalf("hidden node must keep routing its accounts: %v", err)
	}
	if err := mgr.BindAccountWithProfile("acc-1", "n1", false, "tls-x"); err != nil {
		t.Fatalf("rebinding an account already on the hidden node: %v", err)
	}
	if err := mgr.BindAccount("acc-2", "n1", false); !errors.Is(err, ErrNodeHidden) {
		t.Fatalf("new account on hidden node: want ErrNodeHidden, got %v", err)
	}
	if err := mgr.BindAccount("acc-2", "n1", true); !errors.Is(err, ErrNodeHidden) {
		t.Fatalf("new shadow on hidden node: want ErrNodeHidden, got %v", err)
	}
	if _, err := mgr.SetNodeHidden("n1", false); err != nil {
		t.Fatalf("unhide: %v", err)
	}
	if err := mgr.BindAccount("acc-2", "n1", false); err != nil {
		t.Fatalf("bind after unhide: %v", err)
	}
}

func TestSharedNodeStaysFailClosedForEveryAccount(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1, seedHealthyNode("n1", "sub-1", "198.51.100.70", 20001))
	if _, err := mgr.SetNodeCapacity("n1", UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	accounts := []string{"acc-a", "acc-b", "acc-c"}
	for _, acc := range accounts {
		if err := mgr.BindAccount(acc, "n1", false); err != nil {
			t.Fatalf("bind %s: %v", acc, err)
		}
	}
	expectAll := func(stage string, wantErr bool) {
		t.Helper()
		for _, acc := range accounts {
			_, err := mgr.ResolveDialTarget(acc)
			if wantErr && !errors.Is(err, ErrExitCircuitOpen) {
				t.Fatalf("%s: %s must fail closed, got %v", stage, acc, err)
			}
			if !wantErr && err != nil {
				t.Fatalf("%s: %s should route, got %v", stage, acc, err)
			}
		}
	}
	expectAll("healthy", false)

	// Exit IP drift trips the breaker for every account on the node.
	if err := mgr.ReportProbe("n1", "198.51.100.99", 40, true); err != nil {
		t.Fatalf("ReportProbe: %v", err)
	}
	expectAll("drift", true)
	if err := mgr.ConfirmExitDrift("n1"); err != nil {
		t.Fatalf("ConfirmExitDrift: %v", err)
	}
	expectAll("drift confirmed", false)

	// Three failed probes open the circuit for all of them.
	for i := 0; i < 3; i++ {
		if err := mgr.ReportProbe("n1", "", 0, false); err != nil {
			t.Fatalf("ReportProbe fail: %v", err)
		}
	}
	expectAll("circuit open", true)
	if err := mgr.ReportProbe("n1", "198.51.100.99", 30, true); err != nil {
		t.Fatalf("ReportProbe recover: %v", err)
	}
	expectAll("recovered", false)

	// Disabling the node cuts all of them, hiding does not.
	if _, err := mgr.SetNodeHidden("n1", true); err != nil {
		t.Fatalf("SetNodeHidden: %v", err)
	}
	expectAll("hidden", false)
	if _, err := mgr.SetNodeEnabled("n1", false); err != nil {
		t.Fatalf("SetNodeEnabled: %v", err)
	}
	expectAll("disabled", true)
}

func TestVMSlotReservationKeepsExitExclusive(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1,
		seedHealthyNode("n1", "sub-1", "203.0.113.80", 20001),
		seedHealthyNode("n2", "sub-1", "203.0.113.80", 20002), // same exit IP as n1
		seedHealthyNode("n3", "sub-1", "203.0.113.81", 20003),
	)
	for _, id := range []string{"n1", "n2", "n3"} {
		if _, err := mgr.SetNodeCapacity(id, UnlimitedAccounts); err != nil {
			t.Fatalf("SetNodeCapacity %s: %v", id, err)
		}
	}
	if err := mgr.BindAccount("acc-vm", "n1", false); err != nil {
		t.Fatalf("bind slot account: %v", err)
	}
	if err := mgr.ReserveExclusive("n1", "acc-vm"); err != nil {
		t.Fatalf("ReserveExclusive: %v", err)
	}
	// Even on an unlimited node, nobody else gets the reserved exit (nor its IP via a sibling).
	if err := mgr.BindAccount("acc-2", "n1", false); !errors.Is(err, ErrExitReserved) {
		t.Fatalf("bind on reserved node: want ErrExitReserved, got %v", err)
	}
	if err := mgr.BindAccount("acc-2", "n2", false); !errors.Is(err, ErrExitReserved) {
		t.Fatalf("bind on reserved exit IP via sibling: want ErrExitReserved, got %v", err)
	}
	if free := mgr.Capacity()["n2"].FreeSlots; free != 0 {
		t.Fatalf("sibling of a reserved exit must show 0 free slots, got %d", free)
	}
	if holder := mgr.Capacity()["n1"].ReservedBy; holder != "acc-vm" {
		t.Fatalf("ReservedBy = %q", holder)
	}
	// Shadow followers keep their old exemption; the slot account itself can rebind.
	if err := mgr.BindAccount("acc-vm-shadow", "n1", true); err != nil {
		t.Fatalf("shadow on reserved node: %v", err)
	}
	if err := mgr.BindAccountWithProfile("acc-vm", "n1", false, "tls-x"); err != nil {
		t.Fatalf("slot account rebind: %v", err)
	}
	// A second slot cannot reserve the same exit.
	if err := mgr.ReserveExclusive("n2", "acc-other"); !errors.Is(err, ErrExitReserved) {
		t.Fatalf("second reservation on the same IP: want ErrExitReserved, got %v", err)
	}
	// A slot cannot reserve an exit other primary accounts already use.
	if err := mgr.BindAccount("acc-3", "n3", false); err != nil {
		t.Fatalf("bind acc-3: %v", err)
	}
	if err := mgr.ReserveExclusive("n3", "acc-vm2"); !errors.Is(err, ErrExitShared) {
		t.Fatalf("reserve a shared exit: want ErrExitShared, got %v", err)
	}
	// Releasing (slot deleted) reopens the exit.
	mgr.ReleaseExclusive("n1", "someone-else") // not the holder: no-op
	if err := mgr.BindAccount("acc-2", "n1", false); !errors.Is(err, ErrExitReserved) {
		t.Fatalf("foreign release must not free the exit, got %v", err)
	}
	mgr.ReleaseExclusive("n1", "acc-vm")
	if err := mgr.BindAccount("acc-2", "n1", false); err != nil {
		t.Fatalf("bind after release: %v", err)
	}
}

func TestSyncKeepsNodeSettingsAndExitIntel(t *testing.T) {
	t.Parallel()
	mgr := syncedManager(t, 1, seedHealthyNode("n1", "sub-1", "203.0.113.90", 20001))
	if _, err := mgr.SetNodeCapacity("n1", 7); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	if _, err := mgr.SetNodeHidden("n1", true); err != nil {
		t.Fatalf("SetNodeHidden: %v", err)
	}
	at := time.Date(2026, 11, 30, 8, 0, 0, 0, time.UTC)
	if _, err := mgr.SetNodeExitCountry("n1", "JP", "203.0.113.90", at); err != nil {
		t.Fatalf("SetNodeExitCountry: %v", err)
	}
	if _, err := mgr.SetNodePlatformChecks("n1", []PlatformCheck{
		{Platform: PlatformOpenAI, Status: PlatformAvailable, CheckedAt: at},
		{Platform: PlatformAnthropic, Status: PlatformRestricted, CheckedAt: at},
	}); err != nil {
		t.Fatalf("SetNodePlatformChecks: %v", err)
	}
	// A newer partial result replaces only its own platform.
	if _, err := mgr.SetNodePlatformChecks("n1", []PlatformCheck{
		{Platform: PlatformAnthropic, Status: PlatformAvailable, CheckedAt: at.Add(time.Hour)},
	}); err != nil {
		t.Fatalf("SetNodePlatformChecks: %v", err)
	}

	// The feed re-delivers the node without any of those fields.
	fresh := seedHealthyNode("n1", "sub-1", "", 20001)
	fresh.Health = ""
	if _, err := mgr.SyncNodes("sub-1", []Node{fresh}, false); err != nil {
		t.Fatalf("resync: %v", err)
	}
	n, _ := mgr.GetNode("n1")
	if n.MaxAccounts != 7 || !n.Hidden || n.ExitCountry != "JP" || n.ExitCountryIP != "203.0.113.90" {
		t.Fatalf("settings lost on resync: %+v", n)
	}
	if len(n.PlatformChecks) != 2 || n.PlatformChecks[0].Platform != PlatformAnthropic ||
		n.PlatformChecks[0].Status != PlatformAvailable || n.PlatformChecks[1].Status != PlatformAvailable {
		t.Fatalf("platform checks after merge/resync: %+v", n.PlatformChecks)
	}
	// Snapshots are deep copies.
	n.PlatformChecks[0].Status = PlatformUnknown
	again, _ := mgr.GetNode("n1")
	if again.PlatformChecks[0].Status != PlatformAvailable {
		t.Fatal("GetNode leaked the internal platform check slice")
	}
}
