package handler

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// SettlementService es lo que el handler necesita para liquidar los partidos
type SettlementService interface {
	SettleEvent(ctx context.Context, eventID string, homeScore, awayScore int) (domain.SettlementReport, error)
}

type SettlementHandler struct {
	svc    SettlementService
	logger *slog.Logger
}

// SettlementHanlder atiende las rutas de administración de los resultados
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
	Won          int      `json:"won"`
	Lost         int      `json:"lost"`
	Void         int      `json:"void"`
	StillPending int      `json:"still_pending"`
	Failed       []string `json:"failed"`
}

// RecordResult atiende POST /events/{id}/result: registra el marcador final y liquida las apuestas del partido. Solo para administradores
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
			writeError(w, h.logger, http.StatusInternalServerError, "internal_error", "ocurrió un error interno, intentar más tarde")
		}
		return
	}

	if len(report.Failed) > 0 {
		h.logger.Warn("liquidación incompleta: reenvía el mismo resultado apra reintentar", "event_id", eventID, "failed", len(report.Failed))
	}

	failed := report.Failed
	if failed == nil {
		failed = []string{} // en el JSON, [] Y NO NULL
	}

	writeJSON(w, h.logger, http.StatusOK, settlementResponse{
		EventID:      eventID,
		HomeScore:    *req.HomeScore,
		AwayScore:    *req.AwayScore,
		Won:          report.Won,
		Lost:         report.Lost,
		Void:         report.Void,
		StillPending: report.StillPending,
		Failed:       failed,
	})

}
