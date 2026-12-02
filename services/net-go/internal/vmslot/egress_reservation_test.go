package vmslot

import (
	"errors"
	"testing"

	"github.com/dreamforSh/slipgate/services/net-go/internal/clashpool"
)

// Clash nodes may carry several accounts now; a VM slot must still own its exit alone.
func TestSlotReservesItsExitEvenOnMultiAccountNodes(t *testing.T) {
	t.Parallel()

	pool := setupClashPool(t)
	for _, id := range []string{"clash-1", "clash-2", "clash-3"} {
		if _, err := pool.SetNodeCapacity(id, clashpool.UnlimitedAccounts); err != nil {
			t.Fatalf("SetNodeCapacity %s: %v", id, err)
		}
	}
	mgr := NewManager(pool)
	persona := validPersona("c1b2c3d4e5f60718293a4b5c6d7e8f92", "02:42:ac:11:00:05", "41111111-2222-3333-4444-555555555555")

	// Another primary account already egresses through clash-3: the slot may not take it.
	if err := pool.BindAccount("acc-other", "clash-3", false); err != nil {
		t.Fatalf("bind acc-other: %v", err)
	}
	_, err := mgr.ProvisionSlot(Slot{ID: "vm-x", AccountID: "acc-vm", ClashNodeID: "clash-3", Hypervisor: HypervisorKVM, Persona: persona})
	if !errors.Is(err, ErrSharedSlotEgress) || !errors.Is(err, clashpool.ErrExitShared) {
		t.Fatalf("slot on a shared exit: want ErrSharedSlotEgress/ErrExitShared, got %v", err)
	}
	pool.UnbindAccount("acc-other")

	if err := pool.BindAccount("acc-vm", "clash-3", false); err != nil {
		t.Fatalf("bind slot account: %v", err)
	}
	if _, err := mgr.ProvisionSlot(Slot{ID: "vm-x", AccountID: "acc-vm", ClashNodeID: "clash-3", Hypervisor: HypervisorKVM, Persona: persona}); err != nil {
		t.Fatalf("ProvisionSlot: %v", err)
	}
	// The node is unlimited, yet nobody else may join the slot's exit.
	if err := pool.BindAccount("acc-new", "clash-3", false); !errors.Is(err, clashpool.ErrExitReserved) {
		t.Fatalf("bind next to a slot: want ErrExitReserved, got %v", err)
	}
	// Re-provisioning the same slot (same exit) keeps working.
	if _, err := mgr.ProvisionSlot(Slot{ID: "vm-x", AccountID: "acc-vm", ClashNodeID: "clash-3", Hypervisor: HypervisorKVM, Persona: persona}); err != nil {
		t.Fatalf("re-provision: %v", err)
	}

	// Moving the slot to another exit moves the reservation with it.
	if _, err := mgr.ProvisionSlot(Slot{ID: "vm-x", AccountID: "acc-vm", ClashNodeID: "clash-1", Hypervisor: HypervisorKVM, Persona: persona}); err != nil {
		t.Fatalf("move slot to clash-1: %v", err)
	}
	if err := pool.BindAccount("acc-new", "clash-3", false); err != nil {
		t.Fatalf("old exit should be free after the move: %v", err)
	}
	if err := pool.BindAccount("acc-new2", "clash-2", false); !errors.Is(err, clashpool.ErrExitReserved) {
		t.Fatalf("clash-2 shares clash-1's IP: want ErrExitReserved, got %v", err)
	}

	// Deleting the slot releases the exit.
	if err := mgr.DeleteSlot("vm-x"); err != nil {
		t.Fatalf("DeleteSlot: %v", err)
	}
	if err := pool.BindAccount("acc-new2", "clash-2", false); err != nil {
		t.Fatalf("bind after slot deletion: %v", err)
	}
}

func TestRestoredSlotReclaimsItsExitReservation(t *testing.T) {
	t.Parallel()

	pool := setupClashPool(t)
	if _, err := pool.SetNodeCapacity("clash-3", clashpool.UnlimitedAccounts); err != nil {
		t.Fatalf("SetNodeCapacity: %v", err)
	}
	mgr := NewManager(pool)
	mgr.UpsertRestoredSlot(Slot{
		ID:          "vm-restored",
		AccountID:   "acc-vm",
		ClashNodeID: "clash-3",
		ExitIP:      "198.51.100.103",
		State:       StateReady,
		Persona:     validPersona("d1b2c3d4e5f60718293a4b5c6d7e8f93", "02:42:ac:11:00:06", "51111111-2222-3333-4444-555555555555"),
	})
	if err := pool.BindAccount("acc-new", "clash-3", false); !errors.Is(err, clashpool.ErrExitReserved) {
		t.Fatalf("restored slot must hold its exit: got %v", err)
	}
	if got := pool.Capacity()["clash-3"].ReservedBy; got != "acc-vm" {
		t.Fatalf("ReservedBy = %q", got)
	}
}
