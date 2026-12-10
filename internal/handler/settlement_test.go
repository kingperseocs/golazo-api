package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// fakeSettlementService devuelve el informe o el error indicado y guarda lo que recibió.
type fakeSettlementService struct {
	report domain.SettlementReport
	err    error

	called  bool
	gotID   string
	gotHome int
	gotAway int
}

func (f *fakeSettlementService) SettleEvent(ctx context.Context, eventID string, homeScore, awayScore int) (domain.SettlementReport, error) {
	f.called = true
	f.gotID, f.gotHome, f.gotAway = eventID, homeScore, awayScore
	return f.report, f.err
}

// newResultRequest arma un POST /events/ev-1/result con el id en la ruta.
func newResultRequest(body string) *http.Request {
	req := httptest.NewRequest(http.MethodPost, "/events/ev-1/result", strings.NewReader(body))
	req.SetPathValue("id", "ev-1")
	return req
}

func TestSettlementHandler_RecordResult(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))

	tests := []struct {
		name       string
		body       string
		err        error
		wantStatus int
		wantCode   string
		wantCalled bool
	}{
		{"resultado válido", `{"home_score":2,"away_score":1}`, nil, http.StatusOK, "", true},
		{"0-0 es un marcador válido", `{"home_score":0,"away_score":0}`, nil, http.StatusOK, "", true},
		{"falta un marcador", `{"home_score":2}`, nil, http.StatusBadRequest, "missing_score", false},
		{"JSON roto", `{"home_score":`, nil, http.StatusBadRequest, "invalid_json", false},
		{"partido inexistente", `{"home_score":2,"away_score":1}`, domain.ErrEventNotFound, http.StatusNotFound, "event_not_found", true},
		{"ya tiene otro resultado", `{"home_score":2,"away_score":1}`, domain.ErrResultConflict, http.StatusConflict, "result_conflict", true},
		{"marcador negativo", `{"home_score":-1,"away_score":0}`, domain.ErrInvalidScore, http.StatusUnprocessableEntity, "invalid_score", true},
		{"error inesperado", `{"home_score":2,"away_score":1}`, errors.New("se cayó la conexión"), http.StatusInternalServerError, "internal_error", true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := &fakeSettlementService{err: tt.err}
			h := NewSettlementHandler(svc, discard)
			rec := httptest.NewRecorder()

			h.RecordResult(rec, newResultRequest(tt.body))

			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, se esperaba %d", rec.Code, tt.wantStatus)
			}
			if svc.called != tt.wantCalled {
				t.Errorf("servicio llamado = %v, se esperaba %v", svc.called, tt.wantCalled)
			}
			if tt.wantCode == "" {
				return
			}
			var body errorResponse
			if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
				t.Fatalf("leer respuesta: %v", err)
			}
			if body.Error.Code != tt.wantCode {
				t.Errorf("code = %q, se esperaba %q", body.Error.Code, tt.wantCode)
			}
		})
	}
}

func TestSettlementHandler_Informe(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	svc := &fakeSettlementService{report: domain.SettlementReport{Won: 3, Lost: 5, Void: 1, StillPending: 2}}
	h := NewSettlementHandler(svc, discard)
	rec := httptest.NewRecorder()

	h.RecordResult(rec, newResultRequest(`{"home_score":2,"away_score":1}`))

	if svc.gotID != "ev-1" || svc.gotHome != 2 || svc.gotAway != 1 {
		t.Errorf("servicio recibió %s %d-%d, se esperaba ev-1 2-1", svc.gotID, svc.gotHome, svc.gotAway)
	}
	var body settlementResponse
	if err := json.NewDecoder(rec.Body).Decode(&body); err != nil {
		t.Fatalf("leer respuesta: %v", err)
	}
	if body.Won != 3 || body.Lost != 5 || body.Void != 1 || body.StillPending != 2 || body.Failed == nil {
		t.Errorf("respuesta = %+v, se esperaba 3/5/1/2 y failed = []", body)
	}
}

func TestRequireAdminKey(t *testing.T) {
	discard := slog.New(slog.NewTextHandler(io.Discard, nil))
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusOK) })
	protected := RequireAdminKey("clave-de-administrador-muy-larga-y-secreta", discard)(ok)

	tests := []struct {
		name       string
		header     string
		wantStatus int
	}{
		{"clave correcta", "clave-de-administrador-muy-larga-y-secreta", http.StatusOK},
		{"sin clave", "", http.StatusUnauthorized},
		{"clave incorrecta", "otra-clave", http.StatusUnauthorized},
		{"clave casi igual", "clave-de-administrador-muy-larga-y-secretA", http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/events/ev-1/result", nil)
			if tt.header != "" {
				req.Header.Set("X-Admin-Key", tt.header)
			}
			rec := httptest.NewRecorder()
			protected.ServeHTTP(rec, req)
			if rec.Code != tt.wantStatus {
				t.Errorf("status = %d, se esperaba %d", rec.Code, tt.wantStatus)
			}
		})
	}
}
