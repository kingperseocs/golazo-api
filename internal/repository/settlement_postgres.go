package repository

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/kingperseocs/reyperseobet-backend/internal/domain"
)

// SettlementPostgres registra resultados de partidos y liquida apuestas
type SettlementPostgres struct {
	pool *pgxpool.Pool
}

// NewSettlementPostgres crea el repositorio con el pool de conexiones
func NewSettlementPostgres(pool *pgxpool.Pool) *SettlementPostgres {
	return &SettlementPostgres{pool: pool}
}

// -- Primera etapa -> resultado del partido
const lockEventSQL = `
SELECT status, home_score, away_score
FROM events
WHERE id = $1
FOR UPDATE
`

const finishEventSQL = `
UPDATE events
SET status = 'finished', home_score = $2, away_score = $3, updated_at = now()
WHERE id = $1
`

const eventSelectionSQL = `
SELECT s.id, m.type, s.code
FROM selections s
JOIN markets m ON m.id = s.market_id
WHERE m.event_id = $1
`

const setSelectionResultSQL = `
UPDATE selections
SET result = $2, updated_at = now()
WHERE id = $1
`

const settleMarketsSQL = `
UPDATE markets
SET status = 'settled'
WHERE event_id = $1
`

// Copia el resultado de cada selección a las apuestas que la eligieron
const propagateResultsSQL = `
UPDATE bet_selections bs
SET result = s.result
FROM selections s
JOIN markets m ON m.id = s.market_id
WHERE bs.selection_id = s.id
	AND m.event_id = $1
	AND bs.result = 'pending'
`

/*
RecordResult registra el marcador final de un partido y el resultado de cada una de sus selecciones, en una sola transacción
*/
/*
Es idempotente: si el partido ya terminó con el mismo marcador y el resultado, no hace nada y no devuelve error.
Si terminó con otro amrcador (o se canceló), devuelve domain.ErrResultCOnflict.
*/
func (r *SettlementPostgres) RecordResult(ctx context.Context, eventID string, homeScore, awayScore int) error {
	return pgx.BeginFunc(ctx, r.pool, func(dbTx pgx.Tx) error {
		// 1. Bloquear el partido dos registrados simultáneos se hacen en fila
		var status string
		var savedHome, savedAway *int // NULL mientras el partido no termina
		err := dbTx.QueryRow(ctx, lockEventSQL, eventID).Scan(&status, &savedHome, &savedAway)
		if err != nil {
			return mapEventError(err)
		}

		// 2. Ya tiene resultado?
		switch status {
		case "finished":
			if *savedHome == homeScore && *savedAway == awayScore {
				return nil // reintento con el mismo marcador: nada que hacer
			}
			return domain.ErrResultConflict
		case "cancelled":
			return domain.ErrResultConflict
		}

		// 3. Decidir el resultado de cada selección (antes de escribir nada).
		outcomes, err := resolveOutcomes(ctx, dbTx, eventID, homeScore, awayScore)
		if err != nil {
			return err
		}

		// 4. Guardar todo.
		if _, err := dbTx.Exec(ctx, finishEventSQL, eventID, homeScore, awayScore); err != nil {
			return fmt.Errorf("guardar resultado: %w", err)
		}
		for _, o := range outcomes {
			if _, err := dbTx.Exec(ctx, setSelectionResultSQL, o.selectionID, string(o.result)); err != nil {
				return fmt.Errorf("guardar resultado de la seleccion")
			}
		}
		if _, err := dbTx.Exec(ctx, settleMarketsSQL, eventID); err != nil {
			return fmt.Errorf("cerrar mercados: %w", err)
		}
		if _, err := dbTx.Exec(ctx, propagateResultsSQL, eventID); err != nil {
			return fmt.Errorf("copair resultados a las apuestas: %w", err)
		}
		return nil
	})
}

// es el resultado para una selección del partido
type selectionOutcome struct {
	selectionID string
	result      domain.SelectionResult
}

// lee las selecciones del partido y decide si cada una ganó o perdió
func resolveOutcomes(ctx context.Context, dbTx pgx.Tx, eventID string, homeScore, awayScore int) ([]selectionOutcome, error) {
	rows, err := dbTx.Query(ctx, eventSelectionSQL, eventID)
	if err != nil {
		return nil, fmt.Errorf("leer selecciones del partido: %w", err)
	}
	defer rows.Close()

	var outcomes []selectionOutcome
	for rows.Next() {
		var id, marketType, code string
		if err := rows.Scan(&id, &marketType, &code); err != nil {
			return nil, fmt.Errorf("leer selección: %w", err)
		}
		result, err := domain.ResolveSelection(marketType, code, homeScore, awayScore)
		if err != nil {
			return nil, err
		}
		outcomes = append(outcomes, selectionOutcome{selectionID: id, result: result})
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recorrer selecciones: %w", err)
	}
	return outcomes, nil
}

// esta funcion verifica que un partido que no existe (o un id no es UUID) es ErrEventNotFound
func mapEventError(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrEventNotFound
	}
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == pgInvalidTextRepresentation {
		return domain.ErrEventNotFound
	}
	return fmt.Errorf("bloquear partido: %w", err)
}

// Fase 2 -> Liquidar cada apuesta (lo más importante)
const pendingBetsOfEventSQL = `
SELECT DISTINCT b.id
FROM bets b
JOIN bet_selections bs ON bs.bet_id = b.id
JOIN selections s      ON s.id = bs.selection_id
JOIN markets m         ON m.id = s.market_id
WHERE m.event_id = $1 AND b.status = 'pending'`

// esta función devuelve las apuestas pendientes que tienen alguna selección del partido
func (r *SettlementPostgres) PendingBetIDs(ctx context.Context, eventID string) ([]string, error) {
	rows, err := r.pool.Query(ctx, pendingBetsOfEventSQL, eventID)
	if err != nil {
		return nil, fmt.Errorf("buscar apuestas del partido: %w", err)
	}
	defer rows.Close()

	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("leer id de apuesta: %w", err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recorrer apuestas del partido: %w", err)
	}
	return ids, nil
}

const lockBetSQL = `
SELECT wallet_id, stake_cents, status
FROM bets 
WHERE ID = $1
FOR UPDATE
`

const betLegsSQL = `
SELECT odds_milli, result
FROM bet_selections
WHERE bet_id = $1
`

const lockWalletByIDSQL = `
SELECT id, user_id, type, currency, balance_cents, created_at, updated_at
FROM wallets
WHERE id = $1
FOR UPDATE
`

const settleBetsSQL = `
UPDATE bets
SET status = $2, payout_cents = $3, settled_at = now()
WHERE id = $1 AND status = 'pending'
`

// SettleBet liquida una apuesta en su propia transacción: decide si ganó, perdió o se anuló, guarda el resultado y paga lo que corresponda.
// Es idempotente: una apuesta ya liquidada no se toca, y una que todavía tiene selecciones pendientes sigue esperando. Devuelve cómo quedó.
func (r *SettlementPostgres) SettleBet(ctx context.Context, betID string) (domain.Settlement, error) {
	var settlement domain.Settlement

	err := pgx.BeginFunc(ctx, r.pool, func(dbTx pgx.Tx) error {
		// 1. Bloquear la apuesta
		var walletID, status string
		var stakeCents int64
		if err := dbTx.QueryRow(ctx, lockBetSQL, betID).Scan(&walletID, &stakeCents, &status); err != nil {
			return fmt.Errorf("bloquear apuesta: %w", err)
		}
		if status != string(domain.BetPending) {
			settlement.Status = domain.BetStatus(status) // ya liquidado: nada que hacer
			return nil
		}

		// 2. Leer sus selecciones con el resultado de cada una.
		legs, err := loadLegs(ctx, dbTx, betID)
		if err != nil {
			return err
		}

		// 3. La regla de negocio la decide del dominio
		settlement, err = domain.SettleBet(stakeCents, legs)
		if err != nil {
			return err
		}
		if settlement.Status == domain.BetPending {
			return nil
		}

		// 4. Guardar el resultado de la apuesta
		if _, err := dbTx.Exec(ctx, settleBetsSQL, betID, string(settlement.Status), settlement.PayoutCents); err != nil {
			return fmt.Errorf("guardar liquidación: %w", err)
		}

		// 5. Pagar, si hay algo que pagar (una perdida no mueve dinero)
		if settlement.PayoutCents == 0 {
			return nil
		}
		txType := domain.TxBetWin
		if settlement.Status == domain.BetVoid {
			txType = domain.TxBetRefund
		}

		var w domain.Wallet
		err = dbTx.QueryRow(ctx, lockWalletByIDSQL, walletID).Scan(
			&w.ID, &w.UserID, &w.Type, &w.Currency, &w.BalanceCents, &w.CreatedAt, &w.UpdatedAt,
		)
		if err != nil {
			return fmt.Errorf("bloquear billetera: %w", err)
		}
		payTx, err := w.CreditBet(settlement.PayoutCents, txType, betID)
		if err != nil {
			return err
		}
		if _, err := dbTx.Exec(ctx, updateBalanceSQL, w.ID, w.BalanceCents); err != nil {
			return fmt.Errorf("actualizar el saldo: %w", err)
		}
		_, err = dbTx.Exec(ctx, insertLedgerWithReferenceSQL,
			payTx.WalletID, string(payTx.Type), payTx.AmountCents,
			payTx.BalanceAfterCents, payTx.ReferenceID, payTx.IdempotencyKey,
		)
		if err != nil {
			return fmt.Errorf("registrar pago: %w", err)
		}
		return nil
	})
	if err != nil {
		return domain.Settlement{}, err
	}
	return settlement, nil
}

// loadLegs lee las selecciones de una apuesta con su cuota congelada y su resultado.
func loadLegs(ctx context.Context, dbTx pgx.Tx, betID string) ([]domain.SettledLeg, error) {
	rows, err := dbTx.Query(ctx, betLegsSQL, betID)
	if err != nil {
		return nil, fmt.Errorf("leer selecciones de la apuesta: %w", err)
	}
	defer rows.Close()

	var legs []domain.SettledLeg
	for rows.Next() {
		var leg domain.SettledLeg
		var result string
		if err := rows.Scan(&leg.OddsMilli, &result); err != nil {
			return nil, fmt.Errorf("leer selección de la apuesta: %w", err)
		}
		leg.Result = domain.SelectionResult(result)
		legs = append(legs, leg)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("recorrer selecciones de la apuesta: %w", err)
	}
	return legs, nil
}
