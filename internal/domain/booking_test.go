package domain

import (
	"testing"
	"time"
)

func TestVoyage_CanTransition_AllowedAndDenied(t *testing.T) {
	v := &Voyage{Status: VoyageScheduled}
	if err := v.CanTransition(VoyageLoading); err != nil {
		t.Fatalf("scheduled->loading should be allowed, got %v", err)
	}
	if err := v.CanTransition(VoyagePortSkipped); err != nil {
		t.Fatalf("scheduled->port_skipped should be allowed, got %v", err)
	}
	if err := v.CanTransition(VoyageDeparted); err == nil {
		t.Fatal("scheduled->departed should be denied")
	}
	if err := v.CanTransition(VoyageCompleted); err == nil {
		t.Fatal("scheduled->completed should be denied")
	}

	v.Status = VoyageLoading
	if err := v.CanTransition(VoyageDeparted); err != nil {
		t.Fatalf("loading->departed should be allowed, got %v", err)
	}
	if err := v.CanTransition(VoyageRolled); err != nil {
		t.Fatalf("loading->rolled should be allowed, got %v", err)
	}

	v.Status = VoyageDeparted
	if err := v.CanTransition(VoyageCompleted); err != nil {
		t.Fatalf("departed->completed should be allowed, got %v", err)
	}
}

func TestVoyage_Deadlines(t *testing.T) {
	dep := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)
	v := &Voyage{DepartureAt: dep}
	wantCutoff := dep.Add(-72 * time.Hour)
	if got := v.CutoffAt(); !got.Equal(wantCutoff) {
		t.Fatalf("CutoffAt = %v, want %v", got, wantCutoff)
	}
	wantGuarantee := dep.Add(-6 * 24 * time.Hour)
	if got := v.GuaranteeDeadline(); !got.Equal(wantGuarantee) {
		t.Fatalf("GuaranteeDeadline = %v, want %v", got, wantGuarantee)
	}
	wantAmend := dep.Add(-73 * time.Hour)
	if got := v.AmendWindowStart(); !got.Equal(wantAmend) {
		t.Fatalf("AmendWindowStart = %v, want %v", got, wantAmend)
	}
}

func TestBooking_Transition_PendingToLocked(t *testing.T) {
	now := time.Now().UTC()
	b := &Booking{Status: BookingPending}
	if err := b.Transition(BookingLocked, now); err != nil {
		t.Fatalf("pending->locked should succeed: %v", err)
	}
	if b.Status != BookingLocked {
		t.Fatalf("status = %s, want locked", b.Status)
	}
	if !b.UpdatedAt.Equal(now) {
		t.Fatalf("UpdatedAt = %v, want %v", b.UpdatedAt, now)
	}
}

func TestBooking_Transition_InvalidPath(t *testing.T) {
	b := &Booking{Status: BookingPending}
	if err := b.Transition(BookingAllocated, time.Now().UTC()); err == nil {
		t.Fatal("pending->allocated should be denied")
	}
	if err := b.Transition(BookingReleased, time.Now().UTC()); err == nil {
		t.Fatal("pending->released should be denied")
	}
	b.Status = BookingLocked
	if err := b.Transition(BookingRolled, time.Now().UTC()); err == nil {
		t.Fatal("locked->rolled should be denied (must be allocated first)")
	}
}

func TestBooking_ApplyAmend_ProducesDiffs(t *testing.T) {
	b := &Booking{
		Status:         BookingLocked,
		CargoValue:     1000,
		ContainerCount: 2,
		DestPort:       PortRotterdam,
	}
	newValue := int64(2000)
	newPort := PortHamburg
	req := AmendRequest{CargoValue: &newValue, DestPort: &newPort}
	diffs, err := b.ApplyAmend(req)
	if err != nil {
		t.Fatalf("amend should succeed: %v", err)
	}
	if len(diffs) != 2 {
		t.Fatalf("expected 2 diffs, got %d", len(diffs))
	}
	if diffs["cargo_value"].Before.(int64) != 1000 || diffs["cargo_value"].After.(int64) != 2000 {
		t.Fatalf("cargo_value diff wrong: %+v", diffs["cargo_value"])
	}
	if diffs["dest_port"].Before.(string) != PortRotterdam || diffs["dest_port"].After.(string) != PortHamburg {
		t.Fatalf("dest_port diff wrong: %+v", diffs["dest_port"])
	}
	if b.CargoValue != 2000 || b.DestPort != PortHamburg {
		t.Fatal("booking fields not mutated")
	}
}

func TestBooking_ApplyAmend_NotLocked(t *testing.T) {
	b := &Booking{Status: BookingPending}
	v := int64(500)
	_, err := b.ApplyAmend(AmendRequest{CargoValue: &v})
	if err == nil {
		t.Fatal("amending a pending booking should fail")
	}
}
