package service

import (
	"context"
	"log/slog"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// SettlementRepository es lo que el servicio necesita para liquidar.
type SettlementRepository interface {
	RecordResult(ctx context.Context, eventID string, homeScore, awayScore int) error
	PendingBetIDs(ctx context.Context, eventID string) ([]string, error)
	SettleBet(ctx context.Context, betID string) (domain.Settlement, error)
}

// SettlementService registra resultados y liquida las apuestas afectadas
type SettlementService struct {
	repo   SettlementRepository
	logger *slog.Logger
}

// NewSettlementService crea el servicio con su repositorio y su logger.
func NewSettlementService(repo SettlementRepository, logger *slog.Logger) *SettlementService {
	return &SettlementService{repo: repo, logger: logger}
}

// SettleEvent registra el marcador final de un partido (etapa 1) y liquida,
//  una por una, sus apuestas pending (etapa 2).

// Si una apuestas falla, se registra en el informe y se sigue con los demás.
// Como todo es idempotente, volver a llamar con el mismo marcador reintente solo las que faltaron
func (s *SettlementService) SettleEvent(ctx context.Context, eventID string, homeScore, awayScore int) (domain.SettlementReport, error) {
	if homeScore < 0 || awayScore < 0 {
		return domain.SettlementReport{}, domain.ErrInvalidScore
	}

	// Etapa 1: el resultado del partido
	if err := s.repo.RecordResult(ctx, eventID, homeScore, awayScore); err != nil {
		return domain.SettlementReport{}, err
	}

	// Etapa 2: cada apuestas en su partido
	betIDs, err := s.repo.PendingBetIDs(ctx, eventID)
	if err != nil {
		return domain.SettlementReport{}, err
	}

	var report domain.SettlementReport
	for _, betID := range betIDs {
		settlement, err := s.repo.SettleBet(ctx, betID)
		if err != nil {
			s.logger.Error("no se puedo liquidar la apuesta", "bet_id", betID, "error", err)
			report.Failed = append(report.Failed, betID)
			continue // una apuesta que falla no detiene a las demás
		}

		switch settlement.Status {
		case domain.BetWon:
			report.Won++
		case domain.BetLost:
			report.Lost++
		case domain.BetVoid:
			report.Void++
		case domain.BetPending:
			report.StillPending++
		}
	}
	return report, nil
}
