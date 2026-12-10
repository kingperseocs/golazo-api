package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// fakeSettlementRepo simula el repositorio: cada apuesta tiene un resultado
// predefinido, o un error.
type fakeSettlementRepo struct {
	recordErr error
	results   map[string]domain.Settlement // id de apuesta → cómo queda
	failing   map[string]bool              // ids que fallan al liquidar
	betIDs    []string

	recordCalled bool
	settled      []string
}

func (f *fakeSettlementRepo) RecordResult(ctx context.Context, eventID string, homeScore, awayScore int) error {
	f.recordCalled = true
	return f.recordErr
}

func (f *fakeSettlementRepo) PendingBetIDs(ctx context.Context, eventID string) ([]string, error) {
	return f.betIDs, nil
}

func (f *fakeSettlementRepo) SettleBet(ctx context.Context, betID string) (domain.Settlement, error) {
	f.settled = append(f.settled, betID)
	if f.failing[betID] {
		return domain.Settlement{}, errors.New("se cayó la conexión")
	}
	return f.results[betID], nil
}

func TestSettleEvent_Informe(t *testing.T) {
	repo := &fakeSettlementRepo{
		betIDs: []string{"b1", "b2", "b3", "b4", "b5"},
		results: map[string]domain.Settlement{
			"b1": {Status: domain.BetWon, PayoutCents: 4_200},
			"b2": {Status: domain.BetLost},
			"b3": {Status: domain.BetVoid, PayoutCents: 2_000},
			"b4": {Status: domain.BetPending},
		},
		failing: map[string]bool{"b5": true},
	}
	svc := NewSettlementService(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))

	report, err := svc.SettleEvent(context.Background(), "ev-1", 2, 1)
	if err != nil {
		t.Fatalf("SettleEvent: %v", err)
	}

	want := domain.SettlementReport{Won: 1, Lost: 1, Void: 1, StillPending: 1, Failed: []string{"b5"}}
	if report.Won != want.Won || report.Lost != want.Lost || report.Void != want.Void || report.StillPending != want.StillPending {
		t.Errorf("informe = %+v, se esperaba %+v", report, want)
	}
	if len(report.Failed) != 1 || report.Failed[0] != "b5" {
		t.Errorf("fallidas = %v, se esperaba [b5]", report.Failed)
	}
	if len(repo.settled) != 5 {
		t.Errorf("se liquidaron %d apuestas, se esperaban las 5 (una falla no detiene a las demás)", len(repo.settled))
	}
}

func TestSettleEvent_ErrorEnLaEtapa1(t *testing.T) {
	repo := &fakeSettlementRepo{recordErr: domain.ErrResultConflict, betIDs: []string{"b1"}}
	svc := NewSettlementService(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))

	_, err := svc.SettleEvent(context.Background(), "ev-1", 0, 0)
	if !errors.Is(err, domain.ErrResultConflict) {
		t.Fatalf("error = %v, se esperaba ErrResultConflict", err)
	}
	if len(repo.settled) != 0 {
		t.Errorf("se liquidaron %d apuestas, no se debía liquidar ninguna", len(repo.settled))
	}
}

func TestSettleEvent_MarcadorNegativo(t *testing.T) {
	repo := &fakeSettlementRepo{}
	svc := NewSettlementService(repo, slog.New(slog.NewTextHandler(io.Discard, nil)))

	if _, err := svc.SettleEvent(context.Background(), "ev-1", -1, 0); !errors.Is(err, domain.ErrInvalidScore) {
		t.Fatalf("error = %v, se esperaba ErrInvalidScore", err)
	}
	if repo.recordCalled {
		t.Error("no se debía tocar la base de datos con un marcador inválido")
	}
}
