package http

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"freightcoord/internal/domain"
	"freightcoord/internal/service"
	"freightcoord/internal/store"
)

func newTestHandler(now time.Time) (*Handler, *service.Coordinator, *time.Time) {
	clockVal := now
	s, _ := store.New("")
	coord := service.New(s, func() time.Time { return clockVal })
	return New(coord), coord, &clockVal
}

func doJSON(t *testing.T, h *Handler, method, path, role string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		reader = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("X-Actor", "test-actor")
	if role != "" {
		req.Header.Set("X-Actor-Role", role)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, req)
	return w
}

func TestHandler_Health(t *testing.T) {
	h, _, _ := newTestHandler(time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC))
	w := doJSON(t, h, "GET", "/healthz", "", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("health status = %d, want 200", w.Code)
	}
	var resp map[string]string
	json.Unmarshal(w.Body.Bytes(), &resp)
	if resp["status"] != "ok" {
		t.Fatalf("health status = %s, want ok", resp["status"])
	}
}

func TestHandler_CreateVoyageBookingGuarantee(t *testing.T) {
	now := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	h, _, _ := newTestHandler(now)
	departure := now.Add(10 * 24 * time.Hour)

	w := doJSON(t, h, "POST", "/api/voyages", "", map[string]any{
		"id": "VH1", "vessel_name": "Haijie Express", "carrier": domain.CarrierHaijie,
		"route": "direct", "departure_at": departure, "capacity": 3,
	})
	if w.Code != http.StatusCreated {
		t.Fatalf("create voyage: %d %s", w.Code, w.Body.String())
	}

	w2 := doJSON(t, h, "POST", "/api/bookings", "", map[string]any{
		"id": "BH1", "voyage_id": "VH1", "cargo_owner": "OwnerA",
		"cargo_type": "energy_storage_cabinet", "cargo_value": 5000,
		"container_count": 1, "dest_port": domain.PortRotterdam,
	})
	if w2.Code != http.StatusCreated {
		t.Fatalf("create booking: %d %s", w2.Code, w2.Body.String())
	}

	w3 := doJSON(t, h, "POST", "/api/bookings/BH1/guarantee", "", map[string]string{"guarantee_ref": "GH1"})
	if w3.Code != http.StatusOK {
		t.Fatalf("guarantee: %d %s", w3.Code, w3.Body.String())
	}
	var booking domain.Booking
	json.Unmarshal(w3.Body.Bytes(), &booking)
	if booking.Status != domain.BookingLocked {
		t.Fatalf("booking status = %s, want locked", booking.Status)
	}
	if booking.SpaceNumber == "" {
		t.Fatal("space number not assigned")
	}
}

func TestHandler_AllocateAndAmend(t *testing.T) {
	now := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	h, coord, clockVal := newTestHandler(now)
	departure := now.Add(10 * 24 * time.Hour)

	doJSON(t, h, "POST", "/api/voyages", "", map[string]any{
		"id": "VA1", "vessel_name": "Haijie Apollo", "carrier": domain.CarrierHaijie,
		"route": "direct", "departure_at": departure, "capacity": 5,
	})
	doJSON(t, h, "POST", "/api/bookings", "", map[string]any{
		"id": "BA1", "voyage_id": "VA1", "cargo_owner": "OwnerA",
		"cargo_type": "power_battery", "cargo_value": 1000,
		"container_count": 1, "dest_port": domain.PortRotterdam,
	})
	doJSON(t, h, "POST", "/api/bookings/BA1/guarantee", "", map[string]string{"guarantee_ref": "GA1"})

	// Move into the amend window.
	*clockVal = departure.Add(-72 * time.Hour).Add(-30 * time.Minute)

	newVal := int64(8000)
	w := doJSON(t, h, "POST", "/api/voyages/VA1/amend", "", map[string]any{
		"amendments": []domain.AmendRequest{
			{BookingID: "BA1", IdempotencyKey: "HK1", CargoValue: &newVal},
		},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("amend: %d %s", w.Code, w.Body.String())
	}
	var resp struct {
		Receipts []domain.AmendReceipt `json:"receipts"`
	}
	json.Unmarshal(w.Body.Bytes(), &resp)
	if len(resp.Receipts) != 1 || !resp.Receipts[0].Success {
		t.Fatalf("amend receipt: %+v", resp.Receipts)
	}
	if resp.Receipts[0].Diffs["cargo_value"].After.(float64) != 8000 {
		t.Fatalf("amend diff wrong: %+v", resp.Receipts[0].Diffs)
	}
	b, _ := coord.GetBooking("BA1")
	if b.CargoValue != 8000 {
		t.Fatalf("cargo value = %d, want 8000", b.CargoValue)
	}
}

func TestHandler_Rollover(t *testing.T) {
	now := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	h, coord, _ := newTestHandler(now)
	departure := now.Add(10 * 24 * time.Hour)

	doJSON(t, h, "POST", "/api/voyages", "", map[string]any{
		"id": "VR1", "vessel_name": "Haijie Atlas", "carrier": domain.CarrierHaijie,
		"route": "direct", "departure_at": departure, "capacity": 5,
	})
	doJSON(t, h, "POST", "/api/bookings", "", map[string]any{
		"id": "BR1", "voyage_id": "VR1", "cargo_owner": "OwnerA",
		"cargo_type": "energy_storage_cabinet", "cargo_value": 1000,
		"container_count": 1, "dest_port": domain.PortRotterdam,
	})
	doJSON(t, h, "POST", "/api/bookings/BR1/guarantee", "", map[string]string{"guarantee_ref": "GR1"})
	doJSON(t, h, "POST", "/api/voyages/VR1/allocate", domain.RoleCarrierRelease, nil)

	w := doJSON(t, h, "POST", "/api/voyages/VR1/rollover", "", map[string]string{"reason": "rolled"})
	if w.Code != http.StatusOK {
		t.Fatalf("rollover: %d %s", w.Code, w.Body.String())
	}
	v, _ := coord.GetVoyage("VR1")
	if v.Status != domain.VoyageRolled {
		t.Fatalf("voyage status = %s, want rolled", v.Status)
	}
	b, _ := coord.GetBooking("BR1")
	if b.Status != domain.BookingReassigned {
		t.Fatalf("booking status = %s, want reassigned", b.Status)
	}

	// Verify audit trail endpoint.
	wAudit := doJSON(t, h, "GET", "/api/voyages/VR1/audit", "", nil)
	if wAudit.Code != http.StatusOK {
		t.Fatalf("audit: %d %s", wAudit.Code, wAudit.Body.String())
	}
	var entries []domain.AuditEntry
	json.Unmarshal(wAudit.Body.Bytes(), &entries)
	if len(entries) == 0 {
		t.Fatal("expected audit entries, got none")
	}
}

func TestHandler_ReleaseSpace_Unauthorized(t *testing.T) {
	now := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	h, _, _ := newTestHandler(now)
	departure := now.Add(10 * 24 * time.Hour)

	doJSON(t, h, "POST", "/api/voyages", "", map[string]any{
		"id": "VU1", "vessel_name": "Haijie Beta", "carrier": domain.CarrierHaijie,
		"route": "direct", "departure_at": departure, "capacity": 5,
	})
	doJSON(t, h, "POST", "/api/bookings", "", map[string]any{
		"id": "BU1", "voyage_id": "VU1", "cargo_owner": "OwnerA",
		"cargo_type": "power_battery", "cargo_value": 1000,
		"container_count": 1, "dest_port": domain.PortHamburg,
	})
	doJSON(t, h, "POST", "/api/bookings/BU1/guarantee", "", map[string]string{"guarantee_ref": "GU1"})

	w := doJSON(t, h, "POST", "/api/bookings/BU1/release", domain.RoleCargoOwner, map[string]string{"actor_role": "cargo_owner"})
	if w.Code != http.StatusForbidden {
		t.Fatalf("release unauthorized: status %d, want 403, body %s", w.Code, w.Body.String())
	}
}

func TestHandler_DeclareReefer(t *testing.T) {
	now := time.Date(2026, 8, 17, 0, 0, 0, 0, time.UTC)
	h, _, _ := newTestHandler(now)
	departure := now.Add(10 * 24 * time.Hour)

	doJSON(t, h, "POST", "/api/voyages", "", map[string]any{
		"id": "VR2", "vessel_name": "Haijie Gamma", "carrier": domain.CarrierHaijie,
		"route": "direct", "departure_at": departure, "capacity": 5,
	})
	doJSON(t, h, "POST", "/api/bookings", "", map[string]any{
		"id": "BR2", "voyage_id": "VR2", "cargo_owner": "OwnerA",
		"cargo_type": "energy_storage_cabinet", "cargo_value": 1000,
		"container_count": 1, "dest_port": domain.PortRotterdam,
	})
	doJSON(t, h, "POST", "/api/bookings/BR2/guarantee", "", map[string]string{"guarantee_ref": "GR2"})
	doJSON(t, h, "POST", "/api/slots", "", map[string]string{"id": "CS-200", "zone": "D"})

	w := doJSON(t, h, "POST", "/api/reefers/declare", "", map[string]string{"booking_id": "BR2", "slot_id": "CS-200"})
	if w.Code != http.StatusOK {
		t.Fatalf("declare reefer: %d %s", w.Code, w.Body.String())
	}
}
