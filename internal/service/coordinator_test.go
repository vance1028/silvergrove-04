package service

import (
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"

	"freightcoord/internal/domain"
	"freightcoord/internal/store"
)

// fakeClock is a thread-safe mutable clock for deterministic time-dependent tests.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (f *fakeClock) Now() time.Time {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.t
}

func (f *fakeClock) Set(t time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.t = t
}

func newTestCoord(now time.Time) (*Coordinator, *fakeClock) {
	s, _ := store.New("")
	clk := &fakeClock{t: now}
	return New(s, clk.Now), clk
}

func mustCreateVoyage(t *testing.T, c *Coordinator, id string, departure time.Time, capacity int, nextID string) {
	t.Helper()
	v := &domain.Voyage{
		ID:           id,
		VesselName:   "Haijie " + id,
		Carrier:      domain.CarrierHaijie,
		Route:        domain.RouteDirect,
		DepartureAt:  departure,
		Capacity:     capacity,
		NextVoyageID: nextID,
	}
	if err := c.CreateVoyage(v, "supervisor"); err != nil {
		t.Fatalf("create voyage %s: %v", id, err)
	}
}

func mustCreateBooking(t *testing.T, c *Coordinator, id, voyageID, owner string, value int64, destPort string) {
	t.Helper()
	b := &domain.Booking{
		ID:             id,
		VoyageID:       voyageID,
		CargoOwner:     owner,
		CargoType:      domain.CargoEnergyStorage,
		CargoValue:     value,
		ContainerCount: 1,
		DestPort:       destPort,
	}
	if err := c.CreateBooking(b, owner); err != nil {
		t.Fatalf("create booking %s: %v", id, err)
	}
}

func TestCoordinator_SubmitGuarantee_LocksSpace(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V1", departure, 3, "")
	mustCreateBooking(t, coord, "B1", "V1", "OwnerA", 1000, domain.PortRotterdam)

	if err := coord.SubmitGuarantee("B1", "G1", "OwnerA"); err != nil {
		t.Fatalf("submit guarantee: %v", err)
	}
	b, _ := coord.GetBooking("B1")
	if b.Status != domain.BookingLocked {
		t.Fatalf("status = %s, want locked", b.Status)
	}
	if b.SpaceNumber == "" {
		t.Fatal("space number not assigned")
	}
	if b.GuaranteeRef != "G1" {
		t.Fatalf("guarantee ref = %s, want G1", b.GuaranteeRef)
	}
	audit := coord.AuditForVoyage("V1")
	foundLock := false
	for _, e := range audit {
		if e.Action == "lock" && e.EntityID == "B1" {
			foundLock = true
		}
	}
	if !foundLock {
		t.Fatal("lock audit entry not found")
	}
}

func TestCoordinator_SubmitGuarantee_DeadlinePassed(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(5 * 24 * time.Hour) // guarantee deadline was 1 day ago
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V2", departure, 3, "")
	mustCreateBooking(t, coord, "B2", "V2", "OwnerA", 1000, domain.PortRotterdam)

	err := coord.SubmitGuarantee("B2", "G2", "OwnerA")
	if !errors.Is(err, domain.ErrDeadlinePassed) {
		t.Fatalf("expected ErrDeadlinePassed, got %v", err)
	}
	b, _ := coord.GetBooking("B2")
	if b.Status != domain.BookingPending {
		t.Fatalf("booking should remain pending, got %s", b.Status)
	}
}

func TestCoordinator_AllocateSpaces_ByCargoValue(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V3", departure, 2, "")
	mustCreateBooking(t, coord, "B3a", "V3", "OwnerA", 3000, domain.PortRotterdam)
	mustCreateBooking(t, coord, "B3b", "V3", "OwnerB", 5000, domain.PortHamburg)
	mustCreateBooking(t, coord, "B3c", "V3", "OwnerC", 1000, domain.PortRotterdam)
	for _, id := range []string{"B3a", "B3b", "B3c"} {
		if err := coord.SubmitGuarantee(id, "G"+id, "owner"); err != nil {
			t.Fatalf("guarantee %s: %v", id, err)
		}
	}

	allocated, err := coord.AllocateSpaces("V3", "carrier")
	if err != nil {
		t.Fatalf("allocate: %v", err)
	}
	if len(allocated) != 2 {
		t.Fatalf("expected 2 allocated, got %d", len(allocated))
	}
	if allocated[0] != "B3b" || allocated[1] != "B3a" {
		t.Fatalf("allocation order = %v, want [B3b B3a] (descending cargo value)", allocated)
	}
	b3b, _ := coord.GetBooking("B3b")
	b3a, _ := coord.GetBooking("B3a")
	b3c, _ := coord.GetBooking("B3c")
	if b3b.Status != domain.BookingAllocated {
		t.Fatalf("B3b (value 5000) should be allocated")
	}
	if b3a.Status != domain.BookingAllocated {
		t.Fatalf("B3a (value 3000) should be allocated")
	}
	if b3c.Status != domain.BookingLocked {
		t.Fatalf("B3c (value 1000) should remain locked (capacity=2), got %s", b3c.Status)
	}
}

func TestCoordinator_ReleaseSpace_OnlyCarrier(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V11", departure, 5, "")
	mustCreateBooking(t, coord, "B11", "V11", "OwnerA", 1000, domain.PortRotterdam)
	coord.SubmitGuarantee("B11", "G11", "OwnerA")

	err := coord.ReleaseSpace("B11", "forwarder", domain.RoleCargoOwner)
	if !errors.Is(err, domain.ErrUnauthorized) {
		t.Fatalf("expected ErrUnauthorized for non-carrier, got %v", err)
	}
	b, _ := coord.GetBooking("B11")
	if b.Status != domain.BookingLocked {
		t.Fatalf("booking should still be locked, got %s", b.Status)
	}

	if err := coord.ReleaseSpace("B11", "carrier", domain.RoleCarrierRelease); err != nil {
		t.Fatalf("carrier release should succeed: %v", err)
	}
	b2, _ := coord.GetBooking("B11")
	if b2.Status != domain.BookingReleased {
		t.Fatalf("booking status = %s, want released", b2.Status)
	}

	err = coord.ReleaseSpace("B11", "carrier", domain.RoleCarrierRelease)
	if !errors.Is(err, domain.ErrAlreadyReleased) {
		t.Fatalf("double release should return ErrAlreadyReleased, got %v", err)
	}
}

func TestCoordinator_AmendBatch_SerialBySpaceNumber(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, clk := newTestCoord(base)
	mustCreateVoyage(t, coord, "V4", departure, 5, "")
	mustCreateBooking(t, coord, "B4a", "V4", "OwnerA", 1000, domain.PortRotterdam)
	mustCreateBooking(t, coord, "B4b", "V4", "OwnerB", 2000, domain.PortRotterdam)
	// Lock B4b first → space V4-001, then B4a → space V4-002
	coord.SubmitGuarantee("B4b", "GB4b", "OwnerB")
	coord.SubmitGuarantee("B4a", "GB4a", "OwnerA")

	// Advance clock into the amend window (30 min before cutoff).
	clk.Set(departure.Add(-72 * time.Hour).Add(-30 * time.Minute))

	newVal := int64(5000)
	newPort := domain.PortHamburg
	// Submit in "wrong" order: B4a first, B4b second.
	reqs := []domain.AmendRequest{
		{BookingID: "B4a", IdempotencyKey: "K1", CargoValue: &newVal},
		{BookingID: "B4b", IdempotencyKey: "K2", DestPort: &newPort},
	}
	receipts, err := coord.AmendBatch(reqs, "forwarder")
	if err != nil {
		t.Fatalf("amend batch: %v", err)
	}
	if len(receipts) != 2 {
		t.Fatalf("expected 2 receipts, got %d", len(receipts))
	}
	if !receipts[0].Success || !receipts[1].Success {
		t.Fatalf("both should succeed: %+v %+v", receipts[0], receipts[1])
	}
	if receipts[0].SpaceNumber != "V4-002" || receipts[1].SpaceNumber != "V4-001" {
		t.Fatalf("space numbers = %s %s, want V4-002 V4-001", receipts[0].SpaceNumber, receipts[1].SpaceNumber)
	}

	// Verify diffs.
	if receipts[0].Diffs["cargo_value"].After.(int64) != 5000 {
		t.Fatalf("B4a diff wrong: %+v", receipts[0].Diffs)
	}
	if receipts[1].Diffs["dest_port"].After.(string) != domain.PortHamburg {
		t.Fatalf("B4b diff wrong: %+v", receipts[1].Diffs)
	}

	// Verify the system processed in space-number order via audit trail.
	audit := coord.AuditForVoyage("V4")
	var amendOrder []string
	for _, e := range audit {
		if e.Action == "amend" {
			amendOrder = append(amendOrder, e.EntityID)
		}
	}
	if len(amendOrder) != 2 {
		t.Fatalf("expected 2 amend audit entries, got %d", len(amendOrder))
	}
	if amendOrder[0] != "B4b" || amendOrder[1] != "B4a" {
		t.Fatalf("amend processing order = %v, want [B4b B4a] (by space number)", amendOrder)
	}
}

func TestCoordinator_AmendBatch_Idempotent(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, clk := newTestCoord(base)
	mustCreateVoyage(t, coord, "V5", departure, 5, "")
	mustCreateBooking(t, coord, "B5", "V5", "OwnerA", 1000, domain.PortRotterdam)
	coord.SubmitGuarantee("B5", "G5", "OwnerA")
	clk.Set(departure.Add(-72 * time.Hour).Add(-30 * time.Minute))

	newVal := int64(3000)
	req := domain.AmendRequest{BookingID: "B5", IdempotencyKey: "IDEMP1", CargoValue: &newVal}
	receipts1, _ := coord.AmendBatch([]domain.AmendRequest{req}, "forwarder")
	if !receipts1[0].Success {
		t.Fatalf("first amend should succeed: %+v", receipts1[0])
	}

	newVal2 := int64(9999)
	req2 := domain.AmendRequest{BookingID: "B5", IdempotencyKey: "IDEMP1", CargoValue: &newVal2}
	receipts2, _ := coord.AmendBatch([]domain.AmendRequest{req2}, "forwarder")
	if receipts2[0].Error != "idempotent replay" {
		t.Fatalf("expected idempotent replay, got: %+v", receipts2[0])
	}

	b5, _ := coord.GetBooking("B5")
	if b5.CargoValue != 3000 {
		t.Fatalf("cargo value = %d, want 3000 (replay must not re-apply)", b5.CargoValue)
	}
}

func TestCoordinator_AmendBatch_WindowClosed(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, clk := newTestCoord(base)
	mustCreateVoyage(t, coord, "V5b", departure, 5, "")
	mustCreateBooking(t, coord, "B5b", "V5b", "OwnerA", 1000, domain.PortRotterdam)
	coord.SubmitGuarantee("B5b", "G5b", "OwnerA")
	// Advance past cutoff.
	clk.Set(departure.Add(-71 * time.Hour))

	newVal := int64(3000)
	req := domain.AmendRequest{BookingID: "B5b", IdempotencyKey: "K", CargoValue: &newVal}
	receipts, _ := coord.AmendBatch([]domain.AmendRequest{req}, "forwarder")
	if receipts[0].Success {
		t.Fatalf("amend after cutoff should fail: %+v", receipts[0])
	}
}

func TestCoordinator_DeclareReefer_SlotConflict(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V6", departure, 5, "")
	mustCreateBooking(t, coord, "B6a", "V6", "OwnerA", 1000, domain.PortRotterdam)
	mustCreateBooking(t, coord, "B6b", "V6", "OwnerB", 2000, domain.PortRotterdam)
	coord.SubmitGuarantee("B6a", "G6a", "OwnerA")
	coord.SubmitGuarantee("B6b", "G6b", "OwnerB")
	coord.CreateSlot(&domain.ReeferSlot{ID: "CS-100", Zone: "C"}, "yard")

	if err := coord.DeclareReefer("B6a", "CS-100", "OwnerA"); err != nil {
		t.Fatalf("first declare should succeed: %v", err)
	}
	err := coord.DeclareReefer("B6b", "CS-100", "OwnerB")
	if !errors.Is(err, domain.ErrSlotConflict) {
		t.Fatalf("expected ErrSlotConflict, got %v", err)
	}
	slot, _ := coord.store.GetSlot("CS-100")
	if slot.BookingID != "B6a" {
		t.Fatalf("slot booking = %s, want B6a", slot.BookingID)
	}
}

func TestCoordinator_Rollover_RerouteSuez(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V7", departure, 5, "") // no next voyage
	mustCreateBooking(t, coord, "B7", "V7", "OwnerA", 1000, domain.PortRotterdam)
	coord.SubmitGuarantee("B7", "G7", "OwnerA")
	coord.AllocateSpaces("V7", "carrier")

	if err := coord.TriggerRollover("V7", "rolled", "supervisor"); err != nil {
		t.Fatalf("rollover: %v", err)
	}
	v, _ := coord.GetVoyage("V7")
	if v.Status != domain.VoyageRolled {
		t.Fatalf("voyage status = %s, want rolled", v.Status)
	}
	b, _ := coord.GetBooking("B7")
	if b.Status != domain.BookingReassigned {
		t.Fatalf("booking status = %s, want reassigned", b.Status)
	}
	if !b.ReroutedToSuez {
		t.Fatal("booking should be rerouted to Suez (no next voyage)")
	}
	clr, ok := coord.store.ClearanceForBooking("B7")
	if !ok {
		t.Fatal("clearance not found")
	}
	if clr.Status != domain.ClearanceRescheduled {
		t.Fatalf("clearance status = %s, want rescheduled", clr.Status)
	}
}

func TestCoordinator_Rollover_ToNextVoyage(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	nextDeparture := base.Add(17 * 24 * time.Hour)
	coord, _ := newTestCoord(base)
	mustCreateVoyage(t, coord, "V8NEXT", nextDeparture, 5, "")
	mustCreateVoyage(t, coord, "V8", departure, 5, "V8NEXT")
	mustCreateBooking(t, coord, "B8", "V8", "OwnerA", 1000, domain.PortHamburg)
	coord.SubmitGuarantee("B8", "G8", "OwnerA")
	coord.AllocateSpaces("V8", "carrier")

	if err := coord.TriggerRollover("V8", "port_skipped", "supervisor"); err != nil {
		t.Fatalf("rollover: %v", err)
	}
	v, _ := coord.GetVoyage("V8")
	if v.Status != domain.VoyagePortSkipped {
		t.Fatalf("voyage status = %s, want port_skipped", v.Status)
	}
	b, _ := coord.GetBooking("B8")
	if b.Status != domain.BookingReassigned {
		t.Fatalf("booking status = %s, want reassigned", b.Status)
	}
	if b.ReassignedVoyageID != "V8NEXT" {
		t.Fatalf("reassigned voyage = %s, want V8NEXT", b.ReassignedVoyageID)
	}
	if b.ReroutedToSuez {
		t.Fatal("booking should NOT be rerouted to Suez (next voyage exists)")
	}
}

func TestCoordinator_ConcurrentAmend_NoRace(t *testing.T) {
	base := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	departure := base.Add(10 * 24 * time.Hour)
	coord, clk := newTestCoord(base)
	mustCreateVoyage(t, coord, "V10", departure, 20, "")
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("B10_%d", i)
		mustCreateBooking(t, coord, id, "V10", fmt.Sprintf("Owner%d", i), int64(1000+i*100), domain.PortRotterdam)
		if err := coord.SubmitGuarantee(id, "G"+id, "owner"); err != nil {
			t.Fatalf("guarantee %s: %v", id, err)
		}
	}
	clk.Set(departure.Add(-72 * time.Hour).Add(-30 * time.Minute))

	var wg sync.WaitGroup
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			id := fmt.Sprintf("B10_%d", idx)
			val := int64(5000 + idx)
			req := domain.AmendRequest{BookingID: id, IdempotencyKey: "KEY_" + id, CargoValue: &val}
			receipts, err := coord.AmendBatch([]domain.AmendRequest{req}, "forwarder")
			if err != nil {
				t.Errorf("amend %s: %v", id, err)
				return
			}
			if !receipts[0].Success {
				t.Errorf("amend %s failed: %+v", id, receipts[0])
			}
		}(i)
	}
	wg.Wait()

	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("B10_%d", i)
		b, _ := coord.GetBooking(id)
		if b.CargoValue != int64(5000+i) {
			t.Errorf("B10_%d cargo value = %d, want %d", i, b.CargoValue, 5000+i)
		}
	}
}
