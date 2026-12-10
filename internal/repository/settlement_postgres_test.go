//go:build integration

package repository_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
	"github.com/kingperseocs/reyperseobet-backend/internal/repository"
)

// eventIDOf devuelve el id del partido de un testMatch.
func eventIDOf(t *testing.T, pool *pgxpool.Pool, m testMatch) string {
	t.Helper()
	var id string
	if err := pool.QueryRow(context.Background(), "SELECT event_id FROM markets WHERE id = $1", m.marketID).Scan(&id); err != nil {
		t.Fatalf("buscar partido: %v", err)
	}
	return id
}

// settleEvent registra el resultado y liquida todas las apuestas pendientes del partido,
// como lo hará el servicio.
func settleEvent(t *testing.T, repo *repository.SettlementPostgres, eventID string, home, away int) {
	t.Helper()
	ctx := context.Background()
	if err := repo.RecordResult(ctx, eventID, home, away); err != nil {
		t.Fatalf("RecordResult: %v", err)
	}
	ids, err := repo.PendingBetIDs(ctx, eventID)
	if err != nil {
		t.Fatalf("PendingBetIDs: %v", err)
	}
	for _, id := range ids {
		if _, err := repo.SettleBet(ctx, id); err != nil {
			t.Fatalf("SettleBet(%s): %v", id, err)
		}
	}
}

// betState lee cómo quedó una apuesta.
func betState(t *testing.T, pool *pgxpool.Pool, betID string) (status string, payout *int64) {
	t.Helper()
	err := pool.QueryRow(context.Background(), "SELECT status, payout_cents FROM bets WHERE id = $1", betID).Scan(&status, &payout)
	if err != nil {
		t.Fatalf("leer apuesta: %v", err)
	}
	return status, payout
}

func TestSettlement_GanadaYPerdida(t *testing.T) {
	pool := newTestPool(t)
	repo := repository.NewSettlementPostgres(pool)

	userID, walletID := userWithBalance(t, pool, 10_000)
	clasico := createMatch(t, pool, "Alianza Lima", "Universitario")
	aLocal := insertBet(t, pool, userID, walletID, "pending", time.Hour, testPick{clasico.home, 2_100})
	alEmpate := insertBet(t, pool, userID, walletID, "pending", time.Hour, testPick{clasico.draw, 3_200})

	settleEvent(t, repo, eventIDOf(t, pool, clasico), 2, 1) // gana Alianza

	if status, payout := betState(t, pool, aLocal); status != "won" || payout == nil || *payout != 2_100 {
		t.Errorf("apuesta a local = %s / %v, se esperaba won / 2100", status, payout)
	}
	if status, payout := betState(t, pool, alEmpate); status != "lost" || payout == nil || *payout != 0 {
		t.Errorf("apuesta al empate = %s / %v, se esperaba lost / 0", status, payout)
	}
	// S/ 100 + S/ 21 de premio (la perdida no mueve dinero), y el ledger cuadra.
	assertLedgerMatches(t, pool, walletID, 12_100)
}

func TestSettlement_Combinada(t *testing.T) {
	pool := newTestPool(t)
	repo := repository.NewSettlementPostgres(pool)

	userID, walletID := userWithBalance(t, pool, 10_000)
	clasico := createMatch(t, pool, "Alianza Lima", "Universitario")
	cristal := createMatch(t, pool, "Sporting Cristal", "Melgar")
	combo := insertBet(t, pool, userID, walletID, "pending", time.Hour,
		testPick{clasico.home, 2_100}, testPick{cristal.home, 2_100})

	// Termina el clásico (acierto), pero falta Cristal: la combinada sigue pendiente.
	settleEvent(t, repo, eventIDOf(t, pool, clasico), 2, 1)
	if status, payout := betState(t, pool, combo); status != "pending" || payout != nil {
		t.Errorf("tras el clásico = %s / %v, se esperaba pending / sin pago", status, payout)
	}
	assertLedgerMatches(t, pool, walletID, 10_000)

	// Termina Cristal (acierto): ahora sí gana. 10.00 × 2.10 × 2.10 = 44.10
	settleEvent(t, repo, eventIDOf(t, pool, cristal), 1, 0)
	if status, payout := betState(t, pool, combo); status != "won" || payout == nil || *payout != 4_410 {
		t.Errorf("tras Cristal = %s / %v, se esperaba won / 4410", status, payout)
	}
	assertLedgerMatches(t, pool, walletID, 14_410)
}

func TestSettlement_CombinadaPerdidaAntes(t *testing.T) {
	pool := newTestPool(t)
	repo := repository.NewSettlementPostgres(pool)

	userID, walletID := userWithBalance(t, pool, 10_000)
	clasico := createMatch(t, pool, "Alianza Lima", "Universitario")
	cristal := createMatch(t, pool, "Sporting Cristal", "Melgar")
	combo := insertBet(t, pool, userID, walletID, "pending", time.Hour,
		testPick{clasico.home, 2_100}, testPick{cristal.home, 2_100})

	// Alianza pierde: la combinada se pierde ya, aunque Cristal no haya jugado.
	settleEvent(t, repo, eventIDOf(t, pool, clasico), 0, 1)
	if status, _ := betState(t, pool, combo); status != "lost" {
		t.Errorf("status = %s, se esperaba lost", status)
	}
}

func TestSettlement_Anulada(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	repo := repository.NewSettlementPostgres(pool)

	userID, walletID := userWithBalance(t, pool, 10_000)
	clasico := createMatch(t, pool, "Alianza Lima", "Universitario")
	betID := insertBet(t, pool, userID, walletID, "pending", time.Hour, testPick{clasico.home, 2_100})

	// Partido cancelado: su selección queda anulada.
	if _, err := pool.Exec(ctx, "UPDATE bet_selections SET result = 'void' WHERE bet_id = $1", betID); err != nil {
		t.Fatalf("anular selección: %v", err)
	}
	got, err := repo.SettleBet(ctx, betID)
	if err != nil {
		t.Fatalf("SettleBet: %v", err)
	}
	if got.Status != domain.BetVoid || got.PayoutCents != 1_000 {
		t.Errorf("= %s / %d, se esperaba void / 1000", got.Status, got.PayoutCents)
	}

	// La devolución queda como bet_refund, no como bet_win.
	var txType string
	err = pool.QueryRow(ctx, "SELECT type FROM wallet_transactions WHERE reference_id = $1", betID).Scan(&txType)
	if err != nil {
		t.Fatalf("buscar movimiento: %v", err)
	}
	if txType != "bet_refund" {
		t.Errorf("tipo de movimiento = %s, se esperaba bet_refund", txType)
	}
	assertLedgerMatches(t, pool, walletID, 11_000)
}

func TestSettlement_Idempotencia(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	repo := repository.NewSettlementPostgres(pool)

	userID, walletID := userWithBalance(t, pool, 10_000)
	clasico := createMatch(t, pool, "Alianza Lima", "Universitario")
	betID := insertBet(t, pool, userID, walletID, "pending", time.Hour, testPick{clasico.home, 2_100})
	eventID := eventIDOf(t, pool, clasico)

	settleEvent(t, repo, eventID, 2, 1)

	// El admin reenvía el mismo resultado y se vuelve a liquidar la misma apuesta.
	if err := repo.RecordResult(ctx, eventID, 2, 1); err != nil {
		t.Errorf("reintento con el mismo marcador: %v", err)
	}
	if _, err := repo.SettleBet(ctx, betID); err != nil {
		t.Errorf("reliquidar: %v", err)
	}
	assertLedgerMatches(t, pool, walletID, 12_100) // se pagó una sola vez

	// Otro marcador para un partido ya terminado: conflicto.
	if err := repo.RecordResult(ctx, eventID, 0, 0); !errors.Is(err, domain.ErrResultConflict) {
		t.Errorf("error = %v, se esperaba ErrResultConflict", err)
	}
}

func TestSettlement_PartidoInexistente(t *testing.T) {
	pool := newTestPool(t)
	repo := repository.NewSettlementPostgres(pool)

	for _, id := range []string{"00000000-0000-0000-0000-000000000000", "abc"} {
		if err := repo.RecordResult(context.Background(), id, 1, 0); !errors.Is(err, domain.ErrEventNotFound) {
			t.Errorf("RecordResult(%q) = %v, se esperaba ErrEventNotFound", id, err)
		}
	}
}

func TestSettlement_RedDeSeguridadDelLedger(t *testing.T) {
	pool := newTestPool(t)
	ctx := context.Background()
	repo := repository.NewSettlementPostgres(pool)

	userID, walletID := userWithBalance(t, pool, 10_000)
	clasico := createMatch(t, pool, "Alianza Lima", "Universitario")
	betID := insertBet(t, pool, userID, walletID, "pending", time.Hour, testPick{clasico.home, 2_100})
	settleEvent(t, repo, eventIDOf(t, pool, clasico), 2, 1)

	// Simulamos un bug: alguien devuelve la apuesta a "pending" por error.
	if _, err := pool.Exec(ctx,
		"UPDATE bets SET status = 'pending', payout_cents = NULL, settled_at = NULL WHERE id = $1", betID); err != nil {
		t.Fatalf("simular bug: %v", err)
	}

	// Liquidar otra vez debe FALLAR: la clave "bet_win:<id>" ya existe en el ledger.
	if _, err := repo.SettleBet(ctx, betID); err == nil {
		t.Error("se esperaba un error: la base de datos debió impedir el segundo pago")
	}
	assertLedgerMatches(t, pool, walletID, 12_100) // sigue pagada una sola vez
}
