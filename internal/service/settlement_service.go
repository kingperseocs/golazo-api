package service

import (
	"context"
	"log/slog"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// SettlementRepository es lo que el servicio necesita de la base de datos.
type SettlementRepository interface {
	RecordResult(ctx context.Context, eventID string, homeScore, awayScore int) error
	PendingBetIDs(ctx context.Context, eventID string) ([]string, error)
}

// SettlementQueue es la cola donde se piden las liquidaciones.
type SettlementQueue interface {
	PublishSettleBet(ctx context.Context, betID string) error
}

// SettlementService registra resultados y encola la liquidación de las apuestas.
type SettlementService struct {
	repo   SettlementRepository
	queue  SettlementQueue
	logger *slog.Logger
}

// NewSettlementService crea el servicio con su repositorio, su cola y su logger.
func NewSettlementService(repo SettlementRepository, queue SettlementQueue, logger *slog.Logger) *SettlementService {
	return &SettlementService{repo: repo, queue: queue, logger: logger}
}

// SettleEvent registra el marcador final de un partido (etapa 1) y deja en la
// cola un mensaje por cada apuesta pendiente (etapa 2). El worker las liquida
// después, en segundo plano.
//
// Es idempotente: reenviar el mismo marcador vuelve a encolar las apuestas que
// sigan pendientes (por ejemplo, si la API se cayó a la mitad). Encolar una
// apuesta dos veces no es un problema: SettleBet es idempotente.
func (s *SettlementService) SettleEvent(ctx context.Context, eventID string, homeScore, awayScore int) (domain.SettlementReport, error) {
	if homeScore < 0 || awayScore < 0 {
		return domain.SettlementReport{}, domain.ErrInvalidScore
	}

	// Etapa 1: el resultado del partido.
	if err := s.repo.RecordResult(ctx, eventID, homeScore, awayScore); err != nil {
		return domain.SettlementReport{}, err
	}

	// Etapa 2: un mensaje por cada apuesta pendiente.
	betIDs, err := s.repo.PendingBetIDs(ctx, eventID)
	if err != nil {
		return domain.SettlementReport{}, err
	}

	var report domain.SettlementReport
	for _, betID := range betIDs {
		if err := s.queue.PublishSettleBet(ctx, betID); err != nil {
			s.logger.Error("no se pudo encolar la apuesta", "bet_id", betID, "error", err)
			report.FailedToSend = append(report.FailedToSend, betID)
			continue // una que falla no detiene a las demás
		}
		report.Queued++
	}
	return report, nil
}
