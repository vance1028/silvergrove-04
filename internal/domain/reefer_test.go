package domain

import (
	"errors"
	"testing"
	"time"
)

func TestReeferSlot_Reserve_FirstWins(t *testing.T) {
	now := time.Now().UTC()
	slot := &ReeferSlot{ID: "CS-001", Zone: "A", Status: SlotAvailable}
	if err := slot.Reserve("BK1", now); err != nil {
		t.Fatalf("first reserve should succeed: %v", err)
	}
	if slot.Status != SlotReserved || slot.BookingID != "BK1" {
		t.Fatalf("slot not reserved correctly: %+v", slot)
	}
}

func TestReeferSlot_Reserve_AlreadyReserved(t *testing.T) {
	now := time.Now().UTC()
	slot := &ReeferSlot{ID: "CS-002", Zone: "B", Status: SlotAvailable}
	_ = slot.Reserve("BK1", now)
	err := slot.Reserve("BK2", now)
	if !errors.Is(err, ErrSlotConflict) {
		t.Fatalf("expected ErrSlotConflict, got %v", err)
	}
	if slot.BookingID != "BK1" {
		t.Fatalf("booking should remain BK1, got %s", slot.BookingID)
	}
	slot.Release()
	if slot.Status != SlotAvailable || slot.BookingID != "" {
		t.Fatalf("release did not clear slot: %+v", slot)
	}
}

func TestGateAppointment_WithinWindow(t *testing.T) {
	now := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)
	windowStart := now.Add(2 * time.Hour)
	g, err := NewGateAppointment("G1", "BK1", "ZheB12345", windowStart, now)
	if err != nil {
		t.Fatalf("gate appointment should succeed: %v", err)
	}
	if g.WindowEnd.Sub(g.WindowStart) != GateWindowDuration {
		t.Fatalf("window duration = %v, want %v", g.WindowEnd.Sub(g.WindowStart), GateWindowDuration)
	}
	if err := g.MarkArrived(windowStart.Add(time.Hour)); err != nil {
		t.Fatalf("arrival within window should succeed: %v", err)
	}
	if g.Status != GateArrived {
		t.Fatalf("status = %s, want arrived", g.Status)
	}
}

func TestGateAppointment_OutsideWindow(t *testing.T) {
	now := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)
	windowStart := now.Add(2 * time.Hour)
	g, _ := NewGateAppointment("G2", "BK1", "ZheB67890", windowStart, now)
	if err := g.MarkArrived(windowStart.Add(3 * time.Hour)); err == nil {
		t.Fatal("arrival after window should fail")
	}
	if g.Status != GateScheduled {
		t.Fatalf("status should remain scheduled, got %s", g.Status)
	}
}

func TestGateAppointment_PastWindowStart(t *testing.T) {
	now := time.Date(2026, 8, 17, 10, 0, 0, 0, time.UTC)
	past := now.Add(-time.Hour)
	if _, err := NewGateAppointment("G3", "BK1", "ZheB99999", past, now); err == nil {
		t.Fatal("creating appointment with past window should fail")
	}
}

func TestDestinationClearance_RescheduleAndNotify(t *testing.T) {
	now := time.Now().UTC()
	d := &DestinationClearance{Status: ClearancePending, DestPort: PortRotterdam, UpdatedAt: now}
	d.Reschedule(now)
	if d.Status != ClearanceRescheduled {
		t.Fatalf("after reschedule status = %s, want rescheduled", d.Status)
	}
	if err := d.Notify(now); err != nil {
		t.Fatalf("notify after reschedule should succeed: %v", err)
	}
	if d.Status != ClearanceNotified {
		t.Fatalf("status = %s, want notified", d.Status)
	}
}
