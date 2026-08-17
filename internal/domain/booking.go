package domain

import (
	"fmt"
	"time"
)

// BookingStatus represents the lifecycle of a space booking.
type BookingStatus string

const (
	BookingPending    BookingStatus = "pending"
	BookingLocked     BookingStatus = "locked"
	BookingAllocated  BookingStatus = "allocated"
	BookingReleased   BookingStatus = "released"
	BookingRolled     BookingStatus = "rolled"
	BookingReassigned BookingStatus = "reassigned"
	BookingCancelled  BookingStatus = "cancelled"
)

// CargoType classifies the goods being shipped.
type CargoType string

const (
	CargoEnergyStorage CargoType = "energy_storage_cabinet"
	CargoPowerBattery  CargoType = "power_battery"
)

// Booking represents a cargo owner's reservation request for voyage space.
type Booking struct {
	ID                 string        `json:"id"`
	VoyageID           string        `json:"voyage_id"`
	CargoOwner         string        `json:"cargo_owner"`
	CargoType          CargoType     `json:"cargo_type"`
	CargoValue         int64         `json:"cargo_value"`
	ContainerCount     int           `json:"container_count"`
	DestPort           string        `json:"dest_port"`
	GuaranteeRef       string        `json:"guarantee_ref,omitempty"`
	SpaceNumber        string        `json:"space_number,omitempty"`
	Status             BookingStatus `json:"status"`
	ReassignedVoyageID string        `json:"reassigned_voyage_id,omitempty"`
	ReroutedToSuez     bool          `json:"rerouted_to_suez,omitempty"`
	CreatedAt          time.Time     `json:"created_at"`
	UpdatedAt          time.Time     `json:"updated_at"`
}

var bookingTransitions = map[BookingStatus][]BookingStatus{
	BookingPending:    {BookingLocked, BookingCancelled},
	BookingLocked:     {BookingAllocated, BookingReleased, BookingCancelled},
	BookingAllocated:  {BookingReleased, BookingRolled},
	BookingReleased:   {},
	BookingRolled:     {BookingReassigned},
	BookingReassigned: {},
	BookingCancelled:  {},
}

// CanTransition validates the booking state machine.
func (b *Booking) CanTransition(next BookingStatus) error {
	allowed, ok := bookingTransitions[b.Status]
	if !ok {
		return fmt.Errorf("%w: unknown booking status %s", ErrInvalidTransition, b.Status)
	}
	for _, s := range allowed {
		if s == next {
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s not allowed", ErrInvalidTransition, b.Status, next)
}

// Transition applies a validated booking state change.
func (b *Booking) Transition(next BookingStatus, now time.Time) error {
	if err := b.CanTransition(next); err != nil {
		return err
	}
	b.Status = next
	b.UpdatedAt = now
	return nil
}

// IsLockedOrBeyond reports whether the space has been locked or progressed further.
func (b *Booking) IsLockedOrBeyond() bool {
	switch b.Status {
	case BookingLocked, BookingAllocated, BookingRolled, BookingReassigned:
		return true
	default:
		return false
	}
}

// AmendRequest describes a single freight forwarder's concurrent amendment.
type AmendRequest struct {
	BookingID      string  `json:"booking_id"`
	IdempotencyKey string  `json:"idempotency_key"`
	CargoValue     *int64  `json:"cargo_value,omitempty"`
	ContainerCount *int    `json:"container_count,omitempty"`
	DestPort       *string `json:"dest_port,omitempty"`
}

// FieldDiff records the before/after of a single amended field.
type FieldDiff struct {
	Before any `json:"before"`
	After  any `json:"after"`
}

// AmendReceipt is the per-booking result returned after serial amendment processing.
type AmendReceipt struct {
	BookingID   string               `json:"booking_id"`
	SpaceNumber string               `json:"space_number"`
	Success     bool                 `json:"success"`
	Diffs       map[string]FieldDiff `json:"diffs,omitempty"`
	Error       string               `json:"error,omitempty"`
}

// ApplyAmend mutates the booking with the requested fields and returns the diffs.
// Only locked or allocated bookings can be amended. Returns an error and no diffs
// if the booking is not in an amendable state.
func (b *Booking) ApplyAmend(req AmendRequest) (map[string]FieldDiff, error) {
	if b.Status != BookingLocked && b.Status != BookingAllocated {
		return nil, fmt.Errorf("%w: booking %s is %s", ErrSpaceNotLocked, b.ID, b.Status)
	}
	diffs := make(map[string]FieldDiff)
	if req.CargoValue != nil && *req.CargoValue != b.CargoValue {
		diffs["cargo_value"] = FieldDiff{Before: b.CargoValue, After: *req.CargoValue}
		b.CargoValue = *req.CargoValue
	}
	if req.ContainerCount != nil && *req.ContainerCount != b.ContainerCount {
		diffs["container_count"] = FieldDiff{Before: b.ContainerCount, After: *req.ContainerCount}
		b.ContainerCount = *req.ContainerCount
	}
	if req.DestPort != nil && *req.DestPort != b.DestPort {
		diffs["dest_port"] = FieldDiff{Before: b.DestPort, After: *req.DestPort}
		b.DestPort = *req.DestPort
	}
	b.UpdatedAt = time.Now().UTC()
	return diffs, nil
}
