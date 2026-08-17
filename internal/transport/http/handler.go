package http

import (
	"encoding/json"
	"errors"
	"net/http"
	"time"

	"freightcoord/internal/domain"
	"freightcoord/internal/service"
)

// Handler wires the Coordinator to HTTP endpoints using the Go 1.22+ ServeMux.
type Handler struct {
	coord *service.Coordinator
	mux   *http.ServeMux
}

// New returns a Handler with all routes registered.
func New(coord *service.Coordinator) *Handler {
	h := &Handler{coord: coord, mux: http.NewServeMux()}
	h.register()
	return h
}

func (h *Handler) register() {
	h.mux.HandleFunc("GET /healthz", h.health)
	h.mux.HandleFunc("POST /api/voyages", h.createVoyage)
	h.mux.HandleFunc("GET /api/voyages", h.listVoyages)
	h.mux.HandleFunc("GET /api/voyages/{id}", h.getVoyage)
	h.mux.HandleFunc("POST /api/bookings", h.createBooking)
	h.mux.HandleFunc("POST /api/bookings/{id}/guarantee", h.submitGuarantee)
	h.mux.HandleFunc("POST /api/voyages/{id}/allocate", h.allocateSpaces)
	h.mux.HandleFunc("POST /api/bookings/{id}/release", h.releaseSpace)
	h.mux.HandleFunc("POST /api/voyages/{id}/amend", h.amendBatch)
	h.mux.HandleFunc("POST /api/slots", h.createSlot)
	h.mux.HandleFunc("POST /api/reefers/declare", h.declareReefer)
	h.mux.HandleFunc("POST /api/gates/appointments", h.bookGate)
	h.mux.HandleFunc("POST /api/bookings/{id}/notify", h.notifyAgent)
	h.mux.HandleFunc("POST /api/voyages/{id}/rollover", h.triggerRollover)
	h.mux.HandleFunc("GET /api/voyages/{id}/audit", h.getAudit)
}

// ServeHTTP delegates to the registered mux.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mux.ServeHTTP(w, r)
}

// --- helpers ---

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func decodeJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func statusForErr(err error) int {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return http.StatusNotFound
	case errors.Is(err, domain.ErrUnauthorized):
		return http.StatusForbidden
	case errors.Is(err, domain.ErrDeadlinePassed),
		errors.Is(err, domain.ErrAmendWindowClosed),
		errors.Is(err, domain.ErrAmendWindowNotOpen),
		errors.Is(err, domain.ErrGateWindowClosed),
		errors.Is(err, domain.ErrSlotConflict),
		errors.Is(err, domain.ErrAlreadyReleased),
		errors.Is(err, domain.ErrSpaceNotLocked):
		return http.StatusConflict
	case errors.Is(err, domain.ErrInvalidTransition):
		return http.StatusUnprocessableEntity
	default:
		return http.StatusBadRequest
	}
}

func actorFrom(r *http.Request) (string, string) {
	actor := r.Header.Get("X-Actor")
	if actor == "" {
		actor = "anonymous"
	}
	role := r.Header.Get("X-Actor-Role")
	if role == "" {
		role = domain.RoleCargoOwner
	}
	return actor, role
}

// --- handlers ---

func (h *Handler) health(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "time": h.coord.Now().Format(time.RFC3339)})
}

type createVoyageReq struct {
	ID           string           `json:"id"`
	VesselName   string           `json:"vessel_name"`
	Carrier      string           `json:"carrier"`
	Route        domain.RouteType `json:"route"`
	DepartureAt  time.Time        `json:"departure_at"`
	Capacity     int              `json:"capacity"`
	NextVoyageID string           `json:"next_voyage_id,omitempty"`
}

func (h *Handler) createVoyage(w http.ResponseWriter, r *http.Request) {
	var req createVoyageReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	v := &domain.Voyage{
		ID:           req.ID,
		VesselName:   req.VesselName,
		Carrier:      req.Carrier,
		Route:        req.Route,
		DepartureAt:  req.DepartureAt,
		Capacity:     req.Capacity,
		NextVoyageID: req.NextVoyageID,
	}
	if err := h.coord.CreateVoyage(v, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, v)
}

func (h *Handler) listVoyages(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, h.coord.ListVoyages())
}

func (h *Handler) getVoyage(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	v, ok := h.coord.GetVoyage(id)
	if !ok {
		writeError(w, http.StatusNotFound, "voyage not found")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

type createBookingReq struct {
	ID             string           `json:"id"`
	VoyageID       string           `json:"voyage_id"`
	CargoOwner     string           `json:"cargo_owner"`
	CargoType      domain.CargoType `json:"cargo_type"`
	CargoValue     int64            `json:"cargo_value"`
	ContainerCount int              `json:"container_count"`
	DestPort       string           `json:"dest_port"`
}

func (h *Handler) createBooking(w http.ResponseWriter, r *http.Request) {
	var req createBookingReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	b := &domain.Booking{
		ID:             req.ID,
		VoyageID:       req.VoyageID,
		CargoOwner:     req.CargoOwner,
		CargoType:      req.CargoType,
		CargoValue:     req.CargoValue,
		ContainerCount: req.ContainerCount,
		DestPort:       req.DestPort,
	}
	if err := h.coord.CreateBooking(b, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, b)
}

type guaranteeReq struct {
	GuaranteeRef string `json:"guarantee_ref"`
}

func (h *Handler) submitGuarantee(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req guaranteeReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	if err := h.coord.SubmitGuarantee(id, req.GuaranteeRef, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	b, _ := h.coord.GetBooking(id)
	writeJSON(w, http.StatusOK, b)
}

func (h *Handler) allocateSpaces(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	actor, _ := actorFrom(r)
	ids, err := h.coord.AllocateSpaces(id, actor)
	if err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"allocated_bookings": ids})
}

type releaseReq struct {
	ActorRole string `json:"actor_role"`
}

func (h *Handler) releaseSpace(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	actor, role := actorFrom(r)
	var req releaseReq
	_ = decodeJSON(r, &req)
	if req.ActorRole != "" {
		role = req.ActorRole
	}
	if err := h.coord.ReleaseSpace(id, actor, role); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	b, _ := h.coord.GetBooking(id)
	writeJSON(w, http.StatusOK, b)
}

type amendBatchReq struct {
	Amendments []domain.AmendRequest `json:"amendments"`
}

func (h *Handler) amendBatch(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req amendBatchReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	receipts, err := h.coord.AmendBatch(req.Amendments, actor)
	if err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"voyage_id": id, "receipts": receipts})
}

type createSlotReq struct {
	ID   string `json:"id"`
	Zone string `json:"zone"`
}

func (h *Handler) createSlot(w http.ResponseWriter, r *http.Request) {
	var req createSlotReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	slot := &domain.ReeferSlot{ID: req.ID, Zone: req.Zone}
	if err := h.coord.CreateSlot(slot, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, slot)
}

type declareReeferReq struct {
	BookingID string `json:"booking_id"`
	SlotID    string `json:"slot_id"`
}

func (h *Handler) declareReefer(w http.ResponseWriter, r *http.Request) {
	var req declareReeferReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	if err := h.coord.DeclareReefer(req.BookingID, req.SlotID, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"booking_id": req.BookingID, "slot_id": req.SlotID, "status": "reserved"})
}

type bookGateReq struct {
	BookingID    string    `json:"booking_id"`
	TruckLicense string    `json:"truck_license"`
	WindowStart  time.Time `json:"window_start"`
}

func (h *Handler) bookGate(w http.ResponseWriter, r *http.Request) {
	var req bookGateReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	actor, _ := actorFrom(r)
	g, err := h.coord.BookGate(req.BookingID, req.TruckLicense, req.WindowStart, actor)
	if err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, g)
}

func (h *Handler) notifyAgent(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	actor, _ := actorFrom(r)
	if err := h.coord.NotifyDestinationAgent(id, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"booking_id": id, "status": "notified"})
}

type rolloverReq struct {
	Reason string `json:"reason"`
}

func (h *Handler) triggerRollover(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	var req rolloverReq
	if err := decodeJSON(r, &req); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if req.Reason == "" {
		req.Reason = "rolled"
	}
	actor, _ := actorFrom(r)
	if err := h.coord.TriggerRollover(id, req.Reason, actor); err != nil {
		writeError(w, statusForErr(err), err.Error())
		return
	}
	v, _ := h.coord.GetVoyage(id)
	writeJSON(w, http.StatusOK, map[string]any{"voyage_id": id, "status": v.Status, "audit": h.coord.AuditForVoyage(id)})
}

func (h *Handler) getAudit(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	writeJSON(w, http.StatusOK, h.coord.AuditForVoyage(id))
}
