package domain

import (
	"fmt"
	"time"
)

// VoyageStatus represents the lifecycle state of a sailing.
type VoyageStatus string

const (
	VoyageScheduled   VoyageStatus = "scheduled"
	VoyageLoading     VoyageStatus = "loading"
	VoyageDeparted    VoyageStatus = "departed"
	VoyageCompleted   VoyageStatus = "completed"
	VoyagePortSkipped VoyageStatus = "port_skipped"
	VoyageRolled      VoyageStatus = "rolled"
)

// RouteType describes the sailing route option.
type RouteType string

const (
	RouteDirect RouteType = "direct"
	RouteSuez   RouteType = "suez"
)

// Known participants and ports.
const (
	CarrierHaijie = "HAIJIE_SHIPPING"
	PortChuanshan = "CNZOS" // Chuanshan port area
	PortRotterdam = "NLRTM"
	PortHamburg   = "DEHAM"
)

// Actor roles referenced in authorization checks.
const (
	RoleCarrierRelease    = "carrier_release_desk"
	RoleFreightSupervisor = "freight_supervisor"
	RoleCargoOwner        = "cargo_owner"
	RoleTruckDispatch     = "truck_dispatch"
	RoleYard              = "chuanshan_yard"
	RoleDestAgent         = "destination_agent"
)

// Voyage represents a single sailing of a vessel operated by the carrier.
type Voyage struct {
	ID           string       `json:"id"`
	VesselName   string       `json:"vessel_name"`
	Carrier      string       `json:"carrier"`
	Route        RouteType    `json:"route"`
	DepartureAt  time.Time    `json:"departure_at"`
	Status       VoyageStatus `json:"status"`
	Capacity     int          `json:"capacity"`
	NextVoyageID string       `json:"next_voyage_id,omitempty"`
	CreatedAt    time.Time    `json:"created_at"`
	UpdatedAt    time.Time    `json:"updated_at"`
}

// CutoffAt returns the cargo cutoff deadline (72h before departure).
func (v *Voyage) CutoffAt() time.Time {
	return v.DepartureAt.Add(-72 * time.Hour)
}

// GuaranteeDeadline returns the guarantee-lock deadline (6 days before departure).
func (v *Voyage) GuaranteeDeadline() time.Time {
	return v.DepartureAt.Add(-6 * 24 * time.Hour)
}

// AmendWindowStart returns when concurrent amendment begins (1h before cutoff).
func (v *Voyage) AmendWindowStart() time.Time {
	return v.CutoffAt().Add(-time.Hour)
}

// AvailableCapacity returns remaining slots given the number already locked/allocated.
func (v *Voyage) AvailableCapacity(used int) int {
	rem := v.Capacity - used
	if rem < 0 {
		return 0
	}
	return rem
}

var voyageTransitions = map[VoyageStatus][]VoyageStatus{
	VoyageScheduled:   {VoyageLoading, VoyagePortSkipped, VoyageRolled},
	VoyageLoading:     {VoyageDeparted, VoyageRolled, VoyagePortSkipped},
	VoyageDeparted:    {VoyageCompleted},
	VoyageCompleted:   {},
	VoyagePortSkipped: {},
	VoyageRolled:      {},
}

// CanTransition validates that moving from the current status to next is legal.
func (v *Voyage) CanTransition(next VoyageStatus) error {
	allowed, ok := voyageTransitions[v.Status]
	if !ok {
		return fmt.Errorf("%w: unknown current status %s", ErrInvalidTransition, v.Status)
	}
	for _, s := range allowed {
		if s == next {
			return nil
		}
	}
	return fmt.Errorf("%w: %s -> %s not allowed", ErrInvalidTransition, v.Status, next)
}

// Transition applies a validated state change and refreshes the updated timestamp.
func (v *Voyage) Transition(next VoyageStatus, now time.Time) error {
	if err := v.CanTransition(next); err != nil {
		return err
	}
	v.Status = next
	v.UpdatedAt = now
	return nil
}
