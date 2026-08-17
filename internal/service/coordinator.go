package service

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"freightcoord/internal/domain"
	"freightcoord/internal/store"
)

// Coordinator orchestrates the four interlocking freight processes: space booking,
// reefer declaration, gate appointment, and destination clearance. It enforces
// deadlines, authorization, the serial amendment-by-space-number rule, and the
// rollover failure-recovery path.
type Coordinator struct {
	store *store.Store
	mu    sync.Mutex
	now   func() time.Time
}

// New returns a Coordinator backed by the given store. A nil clock defaults to UTC now.
func New(s *store.Store, clock func() time.Time) *Coordinator {
	if clock == nil {
		clock = func() time.Time { return time.Now().UTC() }
	}
	return &Coordinator{store: s, now: clock}
}

// Now returns the coordinator's logical clock.
func (c *Coordinator) Now() time.Time { return c.now() }

// --- Entity creation ---

// CreateVoyage registers a new sailing with validation.
func (c *Coordinator) CreateVoyage(v *domain.Voyage, actor string) error {
	if v.ID == "" || v.VesselName == "" || v.Carrier == "" {
		return fmt.Errorf("voyage id, vessel name and carrier are required")
	}
	if v.Capacity <= 0 {
		return fmt.Errorf("voyage capacity must be positive")
	}
	if v.CreatedAt.IsZero() {
		v.CreatedAt = c.now()
	}
	v.UpdatedAt = c.now()
	if v.Status == "" {
		v.Status = domain.VoyageScheduled
	}
	c.store.SaveVoyage(v)
	c.store.AppendAudit(domain.NewAuditEntry("voyage", v.ID, "create", actor, v.VesselName))
	return nil
}

// CreateBooking registers a pending space request from a cargo owner.
func (c *Coordinator) CreateBooking(b *domain.Booking, actor string) error {
	if b.ID == "" || b.VoyageID == "" || b.CargoOwner == "" {
		return fmt.Errorf("booking id, voyage id and cargo owner are required")
	}
	if _, ok := c.store.GetVoyage(b.VoyageID); !ok {
		return fmt.Errorf("%w: voyage %s", domain.ErrNotFound, b.VoyageID)
	}
	if b.CreatedAt.IsZero() {
		b.CreatedAt = c.now()
	}
	b.UpdatedAt = c.now()
	if b.Status == "" {
		b.Status = domain.BookingPending
	}
	c.store.SaveBooking(b)
	c.store.AppendAudit(domain.NewAuditEntry("booking", b.ID, "create", actor, string(b.CargoType)))
	return nil
}

// CreateSlot registers a reefer plug-in position in the yard.
func (c *Coordinator) CreateSlot(slot *domain.ReeferSlot, actor string) error {
	if slot.ID == "" || slot.Zone == "" {
		return fmt.Errorf("slot id and zone are required")
	}
	if slot.Status == "" {
		slot.Status = domain.SlotAvailable
	}
	c.store.SaveSlot(slot)
	c.store.AppendAudit(domain.NewAuditEntry("reefer", slot.ID, "create", actor, slot.Zone))
	return nil
}

// --- Space locking (guarantee submission) ---

// SubmitGuarantee locks a booking's space if submitted at least 6 days before
// departure, assigning a voyage-scoped sequential space number.
func (c *Coordinator) SubmitGuarantee(bookingID, guaranteeRef, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	b, ok := c.store.GetBooking(bookingID)
	if !ok {
		return fmt.Errorf("%w: booking %s", domain.ErrNotFound, bookingID)
	}
	voyage, ok := c.store.GetVoyage(b.VoyageID)
	if !ok {
		return fmt.Errorf("%w: voyage %s", domain.ErrNotFound, b.VoyageID)
	}
	if c.now().After(voyage.GuaranteeDeadline()) {
		return fmt.Errorf("%w: guarantee deadline %s passed", domain.ErrDeadlinePassed, voyage.GuaranteeDeadline().Format(time.RFC3339))
	}
	if b.Status != domain.BookingPending {
		return fmt.Errorf("%w: booking %s is %s, cannot lock", domain.ErrInvalidTransition, bookingID, b.Status)
	}
	seq := c.nextSpaceNumber(b.VoyageID)
	b.SpaceNumber = fmt.Sprintf("%s-%03d", b.VoyageID, seq)
	b.GuaranteeRef = guaranteeRef
	if err := b.Transition(domain.BookingLocked, c.now()); err != nil {
		return err
	}
	c.store.SaveBooking(b)
	c.store.AppendAudit(domain.NewAuditEntry("booking", b.ID, "lock", actor, "guarantee "+guaranteeRef+" space "+b.SpaceNumber))
	return nil
}

func (c *Coordinator) nextSpaceNumber(voyageID string) int {
	maxSeq := 0
	for _, b := range c.store.ListBookings() {
		if b.VoyageID != voyageID || b.SpaceNumber == "" {
			continue
		}
		parts := strings.Split(b.SpaceNumber, "-")
		n, err := strconv.Atoi(parts[len(parts)-1])
		if err != nil {
			continue
		}
		if n > maxSeq {
			maxSeq = n
		}
	}
	return maxSeq + 1
}

// --- Space allocation (carrier, by cargo value) ---

// AllocateSpaces distributes remaining voyage capacity to locked bookings sorted
// by descending cargo value, as the carrier assigns remaining slots.
func (c *Coordinator) AllocateSpaces(voyageID, actor string) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	voyage, ok := c.store.GetVoyage(voyageID)
	if !ok {
		return nil, fmt.Errorf("%w: voyage %s", domain.ErrNotFound, voyageID)
	}
	if voyage.Status != domain.VoyageScheduled && voyage.Status != domain.VoyageLoading {
		return nil, fmt.Errorf("voyage %s is %s, not accepting allocations", voyageID, voyage.Status)
	}

	bookings := c.store.BookingsForVoyage(voyageID)
	var locked []*domain.Booking
	allocated := 0
	for _, b := range bookings {
		switch b.Status {
		case domain.BookingLocked:
			locked = append(locked, b)
		case domain.BookingAllocated:
			allocated++
		}
	}
	sort.Slice(locked, func(i, j int) bool {
		return locked[i].CargoValue > locked[j].CargoValue
	})

	remaining := voyage.AvailableCapacity(allocated)
	allocatedIDs := make([]string, 0, remaining)
	for _, b := range locked {
		if remaining <= 0 {
			break
		}
		if err := b.Transition(domain.BookingAllocated, c.now()); err != nil {
			continue
		}
		c.store.SaveBooking(b)
		c.ensureClearance(b)
		c.store.AppendAudit(domain.NewAuditEntry("booking", b.ID, "allocate", actor, fmt.Sprintf("cargo_value=%d", b.CargoValue)))
		allocatedIDs = append(allocatedIDs, b.ID)
		remaining--
	}
	return allocatedIDs, nil
}

// ensureClearance creates a pending destination-clearance record for a booking.
func (c *Coordinator) ensureClearance(b *domain.Booking) {
	if _, ok := c.store.ClearanceForBooking(b.ID); ok {
		return
	}
	agent := "AGENT_RTM"
	if b.DestPort == domain.PortHamburg {
		agent = "AGENT_HAM"
	}
	clr := &domain.DestinationClearance{
		ID:        domain.NewID("clr"),
		BookingID: b.ID,
		DestPort:  b.DestPort,
		Status:    domain.ClearancePending,
		AgentCode: agent,
		UpdatedAt: c.now(),
	}
	c.store.SaveClearance(clr)
}

// --- Space release (carrier release desk only) ---

// ReleaseSpace releases a locked or allocated space. Only the carrier release
// desk role is authorized.
func (c *Coordinator) ReleaseSpace(bookingID, actor, actorRole string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if actorRole != domain.RoleCarrierRelease {
		return fmt.Errorf("%w: role %s cannot release space", domain.ErrUnauthorized, actorRole)
	}
	b, ok := c.store.GetBooking(bookingID)
	if !ok {
		return fmt.Errorf("%w: booking %s", domain.ErrNotFound, bookingID)
	}
	if b.Status == domain.BookingReleased {
		return fmt.Errorf("%w: booking %s", domain.ErrAlreadyReleased, bookingID)
	}
	if !b.IsLockedOrBeyond() {
		return fmt.Errorf("%w: booking %s is %s", domain.ErrSpaceNotLocked, bookingID, b.Status)
	}
	if err := b.Transition(domain.BookingReleased, c.now()); err != nil {
		return err
	}
	c.store.SaveBooking(b)
	c.releaseSlotForBooking(bookingID, actor)
	c.store.AppendAudit(domain.NewAuditEntry("booking", bookingID, "release", actor, "carrier release desk"))
	return nil
}

func (c *Coordinator) releaseSlotForBooking(bookingID, actor string) {
	for _, slot := range c.store.ListSlots() {
		if slot.BookingID == bookingID {
			slot.Release()
			c.store.SaveSlot(slot)
			c.store.AppendAudit(domain.NewAuditEntry("reefer", slot.ID, "release", actor, "booking "+bookingID))
			return
		}
	}
}

// --- Concurrent amendment (serial by space number) ---

// AmendBatch processes a set of concurrent amendment requests serially, ordered by
// ascending space number (lock order), and returns per-request receipts showing
// the field-level diffs. Idempotency keys prevent duplicate application.
func (c *Coordinator) AmendBatch(requests []domain.AmendRequest, actor string) ([]domain.AmendReceipt, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	type pending struct {
		idx   int
		req   domain.AmendRequest
		space string
	}
	receipts := make([]domain.AmendReceipt, len(requests))
	var queue []pending

	for i, req := range requests {
		b, ok := c.store.GetBooking(req.BookingID)
		if !ok {
			receipts[i] = domain.AmendReceipt{BookingID: req.BookingID, Success: false, Error: domain.ErrNotFound.Error()}
			continue
		}
		voyage, ok := c.store.GetVoyage(b.VoyageID)
		if !ok {
			receipts[i] = domain.AmendReceipt{BookingID: b.ID, SpaceNumber: b.SpaceNumber, Success: false, Error: domain.ErrNotFound.Error()}
			continue
		}
		now := c.now()
		if now.Before(voyage.AmendWindowStart()) {
			receipts[i] = domain.AmendReceipt{BookingID: b.ID, SpaceNumber: b.SpaceNumber, Success: false, Error: domain.ErrAmendWindowNotOpen.Error()}
			continue
		}
		if !now.Before(voyage.CutoffAt()) {
			receipts[i] = domain.AmendReceipt{BookingID: b.ID, SpaceNumber: b.SpaceNumber, Success: false, Error: domain.ErrAmendWindowClosed.Error()}
			continue
		}
		if req.IdempotencyKey != "" {
			if cached, ok := c.store.GetAmendReceipts(req.IdempotencyKey); ok {
				if len(cached) > 0 {
					receipts[i] = cached[0]
					receipts[i].Error = "idempotent replay"
				}
				continue
			}
		}
		queue = append(queue, pending{idx: i, req: req, space: b.SpaceNumber})
	}

	sort.Slice(queue, func(i, j int) bool {
		return queue[i].space < queue[j].space
	})

	for _, it := range queue {
		b, ok := c.store.GetBooking(it.req.BookingID)
		if !ok {
			receipts[it.idx] = domain.AmendReceipt{BookingID: it.req.BookingID, Success: false, Error: domain.ErrNotFound.Error()}
			continue
		}
		diffs, err := b.ApplyAmend(it.req)
		receipt := domain.AmendReceipt{
			BookingID:   b.ID,
			SpaceNumber: b.SpaceNumber,
			Success:     err == nil,
			Diffs:       diffs,
		}
		if err != nil {
			receipt.Error = err.Error()
		} else {
			c.store.SaveBooking(b)
			c.store.AppendAudit(domain.NewAuditEntry("booking", b.ID, "amend", actor, fmt.Sprintf("%d field(s) changed", len(diffs))))
		}
		receipts[it.idx] = receipt
		if it.req.IdempotencyKey != "" {
			c.store.SetAmendReceipts(it.req.IdempotencyKey, []domain.AmendReceipt{receipt})
		}
	}
	return receipts, nil
}

// --- Reefer declaration ---

// DeclareReefer reserves a plug-in slot for a booking. Because the reservation is
// atomic, only one container keeps a given slot when multiple arrive simultaneously.
func (c *Coordinator) DeclareReefer(bookingID, slotID, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	b, ok := c.store.GetBooking(bookingID)
	if !ok {
		return fmt.Errorf("%w: booking %s", domain.ErrNotFound, bookingID)
	}
	if !b.IsLockedOrBeyond() {
		return fmt.Errorf("%w: booking %s is %s", domain.ErrSpaceNotLocked, bookingID, b.Status)
	}
	if err := c.store.ReserveSlot(slotID, bookingID); err != nil {
		return err
	}
	c.store.AppendAudit(domain.NewAuditEntry("reefer", slotID, "declare", actor, "booking "+bookingID))
	return nil
}

// --- Gate appointment ---

// BookGate creates a two-hour-window gate appointment for a truck.
func (c *Coordinator) BookGate(bookingID, truckLicense string, windowStart time.Time, actor string) (*domain.GateAppointment, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	b, ok := c.store.GetBooking(bookingID)
	if !ok {
		return nil, fmt.Errorf("%w: booking %s", domain.ErrNotFound, bookingID)
	}
	if !b.IsLockedOrBeyond() {
		return nil, fmt.Errorf("%w: booking %s is %s", domain.ErrSpaceNotLocked, bookingID, b.Status)
	}
	g, err := domain.NewGateAppointment(domain.NewID("gate"), bookingID, truckLicense, windowStart, c.now())
	if err != nil {
		return nil, err
	}
	c.store.SaveGate(g)
	c.store.AppendAudit(domain.NewAuditEntry("gate", g.ID, "book", actor, "booking "+bookingID))
	return g, nil
}

// --- Destination clearance ---

// NotifyDestinationAgent marks the destination-port clearance as notified.
func (c *Coordinator) NotifyDestinationAgent(bookingID, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	clr, ok := c.store.ClearanceForBooking(bookingID)
	if !ok {
		return fmt.Errorf("%w: clearance for booking %s", domain.ErrNotFound, bookingID)
	}
	if err := clr.Notify(c.now()); err != nil {
		return err
	}
	c.store.SaveClearance(clr)
	c.store.AppendAudit(domain.NewAuditEntry("clearance", clr.ID, "notify", actor, "booking "+bookingID))
	return nil
}

// --- Rollover / failure recovery ---

// TriggerRollover moves a voyage to rolled or port-skipped, then reassigns all
// active bookings: to the next voyage if available, otherwise rerouted to the
// Suez line. Destination clearances are rescheduled so agents can re-plan.
func (c *Coordinator) TriggerRollover(voyageID, reason, actor string) error {
	c.mu.Lock()
	defer c.mu.Unlock()

	voyage, ok := c.store.GetVoyage(voyageID)
	if !ok {
		return fmt.Errorf("%w: voyage %s", domain.ErrNotFound, voyageID)
	}
	nextStatus := domain.VoyageRolled
	if reason == "port_skipped" {
		nextStatus = domain.VoyagePortSkipped
	}
	if err := voyage.Transition(nextStatus, c.now()); err != nil {
		return err
	}
	c.store.SaveVoyage(voyage)
	c.store.AppendAudit(domain.NewAuditEntry("voyage", voyageID, "rollover", actor, reason))

	var reassigned, rerouted int
	for _, b := range c.store.BookingsForVoyage(voyageID) {
		if b.Status != domain.BookingLocked && b.Status != domain.BookingAllocated {
			continue
		}
		if err := b.Transition(domain.BookingRolled, c.now()); err != nil {
			continue
		}
		if voyage.NextVoyageID != "" {
			if nextV, ok := c.store.GetVoyage(voyage.NextVoyageID); ok {
				b.ReassignedVoyageID = nextV.ID
				reassigned++
			} else {
				b.ReroutedToSuez = true
				rerouted++
			}
		} else {
			b.ReroutedToSuez = true
			rerouted++
		}
		_ = b.Transition(domain.BookingReassigned, c.now())
		c.store.SaveBooking(b)
		c.store.AppendAudit(domain.NewAuditEntry("booking", b.ID, "reassign", actor,
			fmt.Sprintf("from %s, suez=%v", voyageID, b.ReroutedToSuez)))

		if clr, ok := c.store.ClearanceForBooking(b.ID); ok {
			clr.Reschedule(c.now())
			c.store.SaveClearance(clr)
			c.store.AppendAudit(domain.NewAuditEntry("clearance", clr.ID, "reschedule", actor, "booking "+b.ID))
		}
	}
	c.store.AppendAudit(domain.NewAuditEntry("voyage", voyageID, "rollover_complete", actor,
		fmt.Sprintf("reassigned=%d rerouted=%d", reassigned, rerouted)))
	return nil
}

// --- Read accessors ---

func (c *Coordinator) GetVoyage(id string) (*domain.Voyage, bool)   { return c.store.GetVoyage(id) }
func (c *Coordinator) GetBooking(id string) (*domain.Booking, bool) { return c.store.GetBooking(id) }
func (c *Coordinator) ListVoyages() []*domain.Voyage                { return c.store.ListVoyages() }
func (c *Coordinator) BookingsForVoyage(id string) []*domain.Booking {
	return c.store.BookingsForVoyage(id)
}
func (c *Coordinator) AuditForVoyage(id string) []domain.AuditEntry {
	return c.store.AuditForVoyage(id)
}

// ProcessRollover implements worker.RolloverProcessor by delegating to TriggerRollover.
// This lets the background worker drive the same recovery logic asynchronously.
func (c *Coordinator) ProcessRollover(voyageID, reason, actor string) error {
	return c.TriggerRollover(voyageID, reason, actor)
}
