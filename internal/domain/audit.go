package domain

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"time"
)

// Shared domain errors used across all packages.
var (
	ErrNotFound             = errors.New("entity not found")
	ErrInvalidTransition    = errors.New("invalid state transition")
	ErrDeadlinePassed       = errors.New("deadline has passed")
	ErrUnauthorized         = errors.New("actor not authorized for this action")
	ErrSlotConflict         = errors.New("reefer slot conflict: slot already reserved")
	ErrGateWindowClosed     = errors.New("gate appointment window has closed")
	ErrCapacityExceeded     = errors.New("voyage capacity exceeded")
	ErrDuplicateIdempotency = errors.New("duplicate idempotent request already applied")
	ErrSpaceNotLocked       = errors.New("booking space is not locked")
	ErrAmendWindowClosed    = errors.New("amendment window has closed")
	ErrAmendWindowNotOpen   = errors.New("amendment window not yet open")
	ErrNoNextVoyage         = errors.New("no next voyage available for reassignment")
	ErrAlreadyReleased      = errors.New("space already released")
)

// NewID generates a short random hex identifier for entities and audit entries.
func NewID(prefix string) string {
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	return prefix + "_" + hex.EncodeToString(b)
}

// AuditEntry records a single state-changing operation for reconciliation.
type AuditEntry struct {
	ID         string    `json:"id"`
	EntityType string    `json:"entity_type"` // voyage, booking, reefer, gate, clearance
	EntityID   string    `json:"entity_id"`
	Action     string    `json:"action"` // lock, allocate, release, amend, rollover, reroute, declare, gate, notify
	Actor      string    `json:"actor"`
	OccurredAt time.Time `json:"occurred_at"`
	Detail     string    `json:"detail"`
}

// NewAuditEntry creates an audit entry stamped with the current time.
func NewAuditEntry(entityType, entityID, action, actor, detail string) AuditEntry {
	return AuditEntry{
		ID:         NewID("aud"),
		EntityType: entityType,
		EntityID:   entityID,
		Action:     action,
		Actor:      actor,
		OccurredAt: time.Now().UTC(),
		Detail:     detail,
	}
}
