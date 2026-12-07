package domain

import (
	"errors"
	"fmt"
)

// corazón

// SelectinResult es como terminó la selección
type SelectionResult string

// SettlementReport resume cómo quedaron las apuestas al liquidar un partido
type SettlementReport struct {
	Won          int
	Lost         int
	Void         int
	StillPending int      // combinadas que esperan otras partidos
	Failed       []string // ids de apuestas que se puedieron liquidar (se puede reintentar)
}

const (
	SelectionPending SelectionResult = "pending"
	SelectionWon     SelectionResult = "won"
	SelectionLost    SelectionResult = "lost"
	SelectionVoid    SelectionResult = "void"
)

var (
	ErrInvalidScore   = errors.New("El marcador no puede ser negativo")
	ErrUnknownMarket  = errors.New("tipo de mercado desconocido")
	ErrUnknownOutcome = errors.New("selección desconocida para este mercado")
	ErrEventNotFound  = errors.New("partido no encontrado")
	ErrResultConflict = errors.New("el partido ya tiene otro resultado registrado o fue cancelado")
)

// ResolveSelection decide si una selección ganó o perdió según el mercado final.
func ResolveSelection(marktType, code string, homeScore, awayScore int) (SelectionResult, error) {
	if homeScore < 0 || awayScore < 0 {
		return "", ErrInvalidScore
	}

	var won bool

	switch marktType {
	case "match_result": //1x2 quien gana el partido
		switch code {
		case "home":
			won = homeScore > awayScore
		case "draw":
			won = homeScore == awayScore
		case "away":
			won = awayScore > homeScore
		default:
			return "", fmt.Errorf("%w: %q en %s", ErrUnknownOutcome, code, marktType)
		}
	case "total_goals_2_5": // más o menos de 2.5 goles en total
		total := homeScore + awayScore
		switch code {
		case "over":
			won = total > 2
		case "under":
			won = total < 3
		default:
			return "", fmt.Errorf("%w: %q en %s", ErrUnknownOutcome, code, marktType)
		}

	default:
		return "", fmt.Errorf("%w: %q", ErrUnknownMarket, marktType)
	}

	if won {
		return SelectionWon, nil
	}
	return SelectionLost, nil
}

// SettledLeg es una selección de la apuesta con su cuota congelada y su resultado
type SettledLeg struct {
	OddsMilli int64
	Result    SelectionResult
}

// Settlement dice cómo queda una apuesta y cuánto se le paga al usuario
type Settlement struct {
	Status      BetStatus
	PayoutCents int64
}

// SettBet decide el estado y el pago de una apuesta según sus selecciones:
// - alguna perdida -> perdida, sin pago (aunque falten partidos)
// - alguna pendiente -> sigue pendiente
// - todas anuladas  -> anulada, se devuelve el monto
// - ganadas (y quizá anuladas) -> ganada: monto x cuotas de las ganadas
//
// Las anuladas valen como cuota 1.00. El redondeo es hacia abajo, igual que en TotalOdds.
func SettleBet(stakeCents int64, legs []SettledLeg) (Settlement, error) {

	if len(legs) == 0 {
		return Settlement{}, ErrNoSelections
	}

	var pending bool

	for _, leg := range legs {
		switch leg.Result {
		case SelectionLost:
			return Settlement{Status: BetLost}, nil // una perdida decide la apuesta,
		case SelectionPending:
			pending = true
		}
	}
	if pending {
		return Settlement{Status: BetPending}, nil
	}

	totalOdds := OddsScale // 1.000
	wonAny := false

	for _, leg := range legs {
		if leg.Result == SelectionWon {
			totalOdds = totalOdds * leg.OddsMilli / OddsScale
			wonAny = true
		}
	}
	if !wonAny {
		return Settlement{Status: BetVoid, PayoutCents: stakeCents}, nil
	}
	return Settlement{Status: BetWon, PayoutCents: PotentialReturn(stakeCents, totalOdds)}, nil
}
