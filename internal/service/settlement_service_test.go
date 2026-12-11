package service

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"testing"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// fakeSettlementRepo simula la base de datos.
type fakeSettlementRepo struct {
	recordErr    error
	betIDs       []string
	recordCalled bool
}

func (f *fakeSettlementRepo) RecordResult(ctx context.Context, eventID string, homeScore, awayScore int) error {
	f.recordCalled = true
	return f.recordErr
}

func (f *fakeSettlementRepo) PendingBetIDs(ctx context.Context, eventID string) ([]string, error) {
	return f.betIDs, nil
}

// fakeQueue guarda lo que se publicó; los ids de failing fallan al publicar.
type fakeQueue struct {
	failing   map[string]bool
	published []string
}

func (f *fakeQueue) PublishSettleBet(ctx context.Context, betID string) error {
	if f.failing[betID] {
		return errors.New("SQS no responde")
	}
	f.published = append(f.published, betID)
	return nil
}

// newTestSettlementService arma el servicio de liquidación con fakes.
// (No se llama newTestService porque ese nombre ya lo usa user_service_test.go.)
func newTestSettlementService(repo *fakeSettlementRepo, q *fakeQueue) *SettlementService {
	return NewSettlementService(repo, q, slog.New(slog.NewTextHandler(io.Discard, nil)))
}

func TestSettleEvent_EncolaLasPendientes(t *testing.T) {
	repo := &fakeSettlementRepo{betIDs: []string{"b1", "b2", "b3"}}
	q := &fakeQueue{failing: map[string]bool{"b2": true}}

	report, err := newTestSettlementService(repo, q).SettleEvent(context.Background(), "ev-1", 2, 1)
	if err != nil {
		t.Fatalf("SettleEvent: %v", err)
	}
	if report.Queued != 2 {
		t.Errorf("encoladas = %d, se esperaban 2", report.Queued)
	}
	if len(report.FailedToSend) != 1 || report.FailedToSend[0] != "b2" {
		t.Errorf("fallidas = %v, se esperaba [b2]", report.FailedToSend)
	}
	if len(q.published) != 2 || q.published[0] != "b1" || q.published[1] != "b3" {
		t.Errorf("publicadas = %v, se esperaba [b1 b3] (una falla no detiene a las demás)", q.published)
	}
}

func TestSettleEvent_ErrorEnLaEtapa1NoEncolaNada(t *testing.T) {
	repo := &fakeSettlementRepo{recordErr: domain.ErrResultConflict, betIDs: []string{"b1"}}
	q := &fakeQueue{}

	_, err := newTestSettlementService(repo, q).SettleEvent(context.Background(), "ev-1", 0, 0)
	if !errors.Is(err, domain.ErrResultConflict) {
		t.Fatalf("error = %v, se esperaba ErrResultConflict", err)
	}
	if len(q.published) != 0 {
		t.Errorf("se publicaron %d mensajes, no se debía publicar ninguno", len(q.published))
	}
}

func TestSettleEvent_MarcadorNegativo(t *testing.T) {
	repo := &fakeSettlementRepo{}
	_, err := newTestSettlementService(repo, &fakeQueue{}).SettleEvent(context.Background(), "ev-1", -1, 0)
	if !errors.Is(err, domain.ErrInvalidScore) {
		t.Fatalf("error = %v, se esperaba ErrInvalidScore", err)
	}
	if repo.recordCalled {
		t.Error("no se debía tocar la base de datos con un marcador inválido")
	}
}
