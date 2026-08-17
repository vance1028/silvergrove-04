package domain

import (
	"fmt"
	"time"
)

// SlotStatus represents the reservation state of a reefer plug-in slot.
type SlotStatus string

const (
	SlotAvailable SlotStatus = "available"
	SlotReserved  SlotStatus = "reserved"
)

// ReeferSlot models a single cold-box plug-in position in the Chuanshan yard.
type ReeferSlot struct {
	ID         string     `json:"id"`
	Zone       string     `json:"zone"`
	Status     SlotStatus `json:"status"`
	BookingID  string     `json:"booking_id,omitempty"`
	ReservedAt time.Time  `json:"reserved_at,omitempty"`
}

// Reserve attempts to lock the slot for the given booking. If the slot is already
// reserved, ErrSlotConflict is returned so the caller can pick an alternative slot.
// This implements the yard rule: only one container keeps a reservation per slot.
func (s *ReeferSlot) Reserve(bookingID string, now time.Time) error {
	if s.Status == SlotReserved {
		return fmt.Errorf("%w: slot %s held by booking %s", ErrSlotConflict, s.ID, s.BookingID)
	}
	s.Status = SlotReserved
	s.BookingID = bookingID
	s.ReservedAt = now
	return nil
}

// Release frees the slot back to available, clearing the booking association.
func (s *ReeferSlot) Release() {
	s.Status = SlotAvailable
	s.BookingID = ""
	s.ReservedAt = time.Time{}
}

// GateStatus represents the state of a port-gate appointment.
type GateStatus string

const (
	GateScheduled GateStatus = "scheduled"
	GateArrived   GateStatus = "arrived"
	GateCompleted GateStatus = "completed"
	GateMissed    GateStatus = "missed"
)

// GateWindow is the two-hour window in which a truck must enter the port.
const GateWindowDuration = 2 * time.Hour

// GateAppointment models a truck's scheduled entry through the port gate.
type GateAppointment struct {
	ID           string     `json:"id"`
	BookingID    string     `json:"booking_id"`
	TruckLicense string     `json:"truck_license"`
	WindowStart  time.Time  `json:"window_start"`
	WindowEnd    time.Time  `json:"window_end"`
	Status       GateStatus `json:"status"`
	CreatedAt    time.Time  `json:"created_at"`
}

// NewGateAppointment creates an appointment enforcing the two-hour window rule.
func NewGateAppointment(id, bookingID, truckLicense string, windowStart, now time.Time) (*GateAppointment, error) {
	if truckLicense == "" {
		return nil, fmt.Errorf("truck license is required")
	}
	if windowStart.Before(now) {
		return nil, fmt.Errorf("%w: window start %s is in the past", ErrGateWindowClosed, windowStart.Format(time.RFC3339))
	}
	return &GateAppointment{
		ID:           id,
		BookingID:    bookingID,
		TruckLicense: truckLicense,
		WindowStart:  windowStart,
		WindowEnd:    windowStart.Add(GateWindowDuration),
		Status:       GateScheduled,
		CreatedAt:    now,
	}, nil
}

// MarkArrived records that the truck arrived within its window.
func (g *GateAppointment) MarkArrived(arrivedAt time.Time) error {
	if g.Status != GateScheduled {
		return fmt.Errorf("%w: appointment %s is %s", ErrInvalidTransition, g.ID, g.Status)
	}
	if arrivedAt.Before(g.WindowStart) || arrivedAt.After(g.WindowStart) {
		return fmt.Errorf("%w: arrived at %s outside window %s-%s", ErrGateWindowClosed, arrivedAt.Format(time.RFC3339), g.WindowStart.Format(time.RFC3339), g.WindowEnd.Format(time.RFC3339))
	}
	g.Status = GateArrived
	return nil
}

// ClearanceStatus represents the destination-port clearance and delivery flow.
type ClearanceStatus string

const (
	ClearancePending     ClearanceStatus = "pending"
	ClearanceNotified    ClearanceStatus = "notified"
	ClearanceRescheduled ClearanceStatus = "rescheduled"
	ClearanceCleared     ClearanceStatus = "cleared"
	ClearanceDelivered   ClearanceStatus = "delivered"
)

// DestinationClearance models the customs-clearance and delivery task at the destination port.
type DestinationClearance struct {
	ID         string          `json:"id"`
	BookingID  string          `json:"booking_id"`
	DestPort   string          `json:"dest_port"`
	Status     ClearanceStatus `json:"status"`
	AgentCode  string          `json:"agent_code"`
	NotifiedAt time.Time       `json:"notified_at,omitempty"`
	UpdatedAt  time.Time       `json:"updated_at"`
}

// Notify marks the destination agent as notified and moves to the notified state.
func (d *DestinationClearance) Notify(now time.Time) error {
	if d.Status != ClearancePending && d.Status != ClearanceRescheduled {
		return fmt.Errorf("%w: clearance %s is %s", ErrInvalidTransition, d.ID, d.Status)
	}
	d.Status = ClearanceNotified
	d.NotifiedAt = now
	d.UpdatedAt = now
	return nil
}

// Reschedule resets the clearance back to the rescheduled state after a rollover
// or route change, so the destination agent must re-plan delivery.
func (d *DestinationClearance) Reschedule(now time.Time) {
	d.Status = ClearanceRescheduled
	d.NotifiedAt = time.Time{}
	d.UpdatedAt = now
}
