package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// SettlementService es lo que el handler necesita para liquidar partidos.
type SettlementService interface {
	SettleEvent(ctx context.Context, eventID string, homeScore, awayScore int) (domain.SettlementReport, error)
}

// SettlementHandler atiende las rutas de administración de resultados.
type SettlementHandler struct {
	svc    SettlementService
	logger *slog.Logger
}

// NewSettlementHandler crea el handler con sus dependencias.
func NewSettlementHandler(svc SettlementService, logger *slog.Logger) *SettlementHandler {
	return &SettlementHandler{svc: svc, logger: logger}
}

// Los marcadores son punteros para distinguir "no vino" (nil) de "vino 0".
type recordResultRequest struct {
	HomeScore *int `json:"home_score"`
	AwayScore *int `json:"away_score"`
}

type settlementResponse struct {
	EventID      string   `json:"event_id"`
	HomeScore    int      `json:"home_score"`
	AwayScore    int      `json:"away_score"`
	Queued       int      `json:"queued"`
	FailedToSend []string `json:"failed_to_send"`
}

// RecordResult atiende POST /events/{id}/result: registra el marcador final
// y encola la liquidación de las apuestas del partido. Solo para administradores.
func (h *SettlementHandler) RecordResult(w http.ResponseWriter, r *http.Request) {
	eventID := r.PathValue("id")
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)

	var req recordResultRequest
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		writeError(w, h.logger, http.StatusBadRequest, "invalid_json", "el cuerpo debe ser un JSON válido")
		return
	}
	if req.HomeScore == nil || req.AwayScore == nil {
		writeError(w, h.logger, http.StatusBadRequest, "missing_score", "home_score y away_score son obligatorios")
		return
	}

	report, err := h.svc.SettleEvent(r.Context(), eventID, *req.HomeScore, *req.AwayScore)
	if err != nil {
		switch {
		case errors.Is(err, domain.ErrEventNotFound):
			writeError(w, h.logger, http.StatusNotFound, "event_not_found", err.Error())
		case errors.Is(err, domain.ErrResultConflict):
			writeError(w, h.logger, http.StatusConflict, "result_conflict", err.Error())
		case errors.Is(err, domain.ErrInvalidScore):
			writeError(w, h.logger, http.StatusUnprocessableEntity, "invalid_score", err.Error())
		default:
			h.logger.Error("liquidar partido falló", "event_id", eventID, "error", err)
			writeError(w, h.logger, http.StatusInternalServerError, "internal_error", "ocurrió un error interno, intenta más tarde")
		}
		return
	}

	if len(report.FailedToSend) > 0 {
		h.logger.Warn("algunas apuestas no se encolaron: reenvía el mismo resultado para reintentar",
			"event_id", eventID, "failed", len(report.FailedToSend))
	}

	failed := report.FailedToSend
	if failed == nil {
		failed = []string{} // en el JSON, [] y no null
	}
	writeJSON(w, h.logger, http.StatusAccepted, settlementResponse{
		EventID:      eventID,
		HomeScore:    *req.HomeScore,
		AwayScore:    *req.AwayScore,
		Queued:       report.Queued,
		FailedToSend: failed,
	})
}
