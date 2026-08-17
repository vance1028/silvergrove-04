package store

import (
	"encoding/json"
	"errors"
	"os"
	"sync"
	"time"

	"freightcoord/internal/domain"
)

// Store is a concurrency-safe, file-backed repository for all domain entities.
// It loads a JSON snapshot at construction (if the path exists) and persists
// after each mutating operation so the service survives restarts.
type Store struct {
	mu       sync.Mutex
	snapshot string

	voyages    map[string]*domain.Voyage
	bookings   map[string]*domain.Booking
	slots      map[string]*domain.ReeferSlot
	gates      map[string]*domain.GateAppointment
	clearances map[string]*domain.DestinationClearance
	audit      []domain.AuditEntry

	// idempotency caches keyed request results
	idempAmend map[string][]domain.AmendReceipt
}

// snapshotData is the on-disk JSON representation.
type snapshotData struct {
	Voyages    []*domain.Voyage               `json:"voyages"`
	Bookings   []*domain.Booking              `json:"bookings"`
	Slots      []*domain.ReeferSlot           `json:"slots"`
	Gates      []*domain.GateAppointment      `json:"gates"`
	Clearances []*domain.DestinationClearance `json:"clearances"`
	Audit      []domain.AuditEntry            `json:"audit"`
}

// New creates a Store backed by the given snapshot path. If path is empty the
// store runs purely in-memory (useful for tests).
func New(path string) (*Store, error) {
	s := &Store{
		snapshot:   path,
		voyages:    make(map[string]*domain.Voyage),
		bookings:   make(map[string]*domain.Booking),
		slots:      make(map[string]*domain.ReeferSlot),
		gates:      make(map[string]*domain.GateAppointment),
		clearances: make(map[string]*domain.DestinationClearance),
		idempAmend: make(map[string][]domain.AmendReceipt),
	}
	if path != "" {
		if err := s.load(); err != nil {
			return nil, err
		}
	}
	return s, nil
}

func (s *Store) load() error {
	data, err := os.ReadFile(s.snapshot)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if len(data) == 0 {
		return nil
	}
	var snap snapshotData
	if err := json.Unmarshal(data, &snap); err != nil {
		return err
	}
	for _, v := range snap.Voyages {
		s.voyages[v.ID] = v
	}
	for _, b := range snap.Bookings {
		s.bookings[b.ID] = b
	}
	for _, sl := range snap.Slots {
		s.slots[sl.ID] = sl
	}
	for _, g := range snap.Gates {
		s.gates[g.ID] = g
	}
	for _, c := range snap.Clearances {
		s.clearances[c.ID] = c
	}
	s.audit = snap.Audit
	return nil
}

func (s *Store) persist() {
	if s.snapshot == "" {
		return
	}
	snap := snapshotData{
		Voyages:    s.voyageSlice(),
		Bookings:   s.bookingSlice(),
		Slots:      s.slotSlice(),
		Gates:      s.gateSlice(),
		Clearances: s.clearanceSlice(),
		Audit:      s.audit,
	}
	data, err := json.MarshalIndent(snap, "", "  ")
	if err != nil {
		return
	}
	tmp := s.snapshot + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.snapshot)
}

// --- Voyage accessors ---

func (s *Store) SaveVoyage(v *domain.Voyage) {
	s.mu.Lock()
	s.voyages[v.ID] = v
	s.persist()
	s.mu.Unlock()
}

func (s *Store) GetVoyage(id string) (*domain.Voyage, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	v, ok := s.voyages[id]
	return v, ok
}

func (s *Store) ListVoyages() []*domain.Voyage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.voyageSlice()
}

func (s *Store) voyageSlice() []*domain.Voyage {
	out := make([]*domain.Voyage, 0, len(s.voyages))
	for _, v := range s.voyages {
		out = append(out, v)
	}
	return out
}

// --- Booking accessors ---

func (s *Store) SaveBooking(b *domain.Booking) {
	s.mu.Lock()
	s.bookings[b.ID] = b
	s.persist()
	s.mu.Unlock()
}

func (s *Store) GetBooking(id string) (*domain.Booking, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.bookings[id]
	return b, ok
}

func (s *Store) ListBookings() []*domain.Booking {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.bookingSlice()
}

// BookingsForVoyage returns all bookings associated with the given voyage,
// including those reassigned to it.
func (s *Store) BookingsForVoyage(voyageID string) []*domain.Booking {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*domain.Booking
	for _, b := range s.bookings {
		if b.VoyageID == voyageID || b.ReassignedVoyageID == voyageID {
			out = append(out, b)
		}
	}
	return out
}

func (s *Store) bookingSlice() []*domain.Booking {
	out := make([]*domain.Booking, 0, len(s.bookings))
	for _, b := range s.bookings {
		out = append(out, b)
	}
	return out
}

// --- Reefer slot accessors ---

func (s *Store) SaveSlot(slot *domain.ReeferSlot) {
	s.mu.Lock()
	s.slots[slot.ID] = slot
	s.persist()
	s.mu.Unlock()
}

func (s *Store) GetSlot(id string) (*domain.ReeferSlot, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	sl, ok := s.slots[id]
	return sl, ok
}

func (s *Store) ListSlots() []*domain.ReeferSlot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.slotSlice()
}

// ReserveSlot attempts an atomic slot reservation under the store lock so that
// simultaneous requests for the same slot never both succeed.
func (s *Store) ReserveSlot(slotID, bookingID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	slot, ok := s.slots[slotID]
	if !ok {
		return domain.ErrNotFound
	}
	if err := slot.Reserve(bookingID, time.Now().UTC()); err != nil {
		return err
	}
	s.persist()
	return nil
}

func (s *Store) slotSlice() []*domain.ReeferSlot {
	out := make([]*domain.ReeferSlot, 0, len(s.slots))
	for _, sl := range s.slots {
		out = append(out, sl)
	}
	return out
}

// --- Gate appointment accessors ---

func (s *Store) SaveGate(g *domain.GateAppointment) {
	s.mu.Lock()
	s.gates[g.ID] = g
	s.persist()
	s.mu.Unlock()
}

func (s *Store) GetGate(id string) (*domain.GateAppointment, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, ok := s.gates[id]
	return g, ok
}

func (s *Store) ListGates() []*domain.GateAppointment {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.gateSlice()
}

func (s *Store) gateSlice() []*domain.GateAppointment {
	out := make([]*domain.GateAppointment, 0, len(s.gates))
	for _, g := range s.gates {
		out = append(out, g)
	}
	return out
}

// --- Clearance accessors ---

func (s *Store) SaveClearance(c *domain.DestinationClearance) {
	s.mu.Lock()
	s.clearances[c.ID] = c
	s.persist()
	s.mu.Unlock()
}

func (s *Store) GetClearance(id string) (*domain.DestinationClearance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.clearances[id]
	return c, ok
}

func (s *Store) ClearanceForBooking(bookingID string) (*domain.DestinationClearance, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.clearances {
		if c.BookingID == bookingID {
			return c, true
		}
	}
	return nil, false
}

func (s *Store) clearanceSlice() []*domain.DestinationClearance {
	out := make([]*domain.DestinationClearance, 0, len(s.clearances))
	for _, c := range s.clearances {
		out = append(out, c)
	}
	return out
}

// --- Audit + idempotency ---

func (s *Store) AppendAudit(e domain.AuditEntry) {
	s.mu.Lock()
	s.audit = append(s.audit, e)
	s.persist()
	s.mu.Unlock()
}

func (s *Store) AuditForEntity(entityID string) []domain.AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.AuditEntry
	for _, e := range s.audit {
		if e.EntityID == entityID {
			out = append(out, e)
		}
	}
	return out
}

func (s *Store) AuditForVoyage(voyageID string) []domain.AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []domain.AuditEntry
	for _, e := range s.audit {
		if e.EntityType == "voyage" && e.EntityID == voyageID {
			out = append(out, e)
		}
		if e.EntityType == "booking" {
			if b, ok := s.bookings[e.EntityID]; ok && (b.VoyageID == voyageID || b.ReassignedVoyageID == voyageID) {
				out = append(out, e)
			}
		}
	}
	return out
}

// GetAmendReceipts returns a cached idempotent amend result, if present.
func (s *Store) GetAmendReceipts(key string) ([]domain.AmendReceipt, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	r, ok := s.idempAmend[key]
	return r, ok
}

// SetAmendReceipts caches an idempotent amend result.
func (s *Store) SetAmendReceipts(key string, receipts []domain.AmendReceipt) {
	s.mu.Lock()
	s.idempAmend[key] = receipts
	s.mu.Unlock()
}

// AllAudit returns every audit entry (used by tests and reconciliation endpoints).
func (s *Store) AllAudit() []domain.AuditEntry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]domain.AuditEntry, len(s.audit))
	copy(out, s.audit)
	return out
}
