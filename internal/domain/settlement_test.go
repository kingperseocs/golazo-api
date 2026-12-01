package domain

import (
	"errors"
	"testing"
)

func TestResolveSelection(t *testing.T) {
	tests := []struct {
		name       string
		market     string
		code       string
		home, away int
		want       SelectionResult
		wantErr    error
	}{
		// Resultado final (1X2)
		{"2-1: gana local", "match_result", "home", 2, 1, SelectionWon, nil},
		{"2-1: empate pierde", "match_result", "draw", 2, 1, SelectionLost, nil},
		{"2-1: visita pierde", "match_result", "away", 2, 1, SelectionLost, nil},
		{"1-1: empate gana", "match_result", "draw", 1, 1, SelectionWon, nil},
		{"0-0: empate gana", "match_result", "draw", 0, 0, SelectionWon, nil},
		{"0-2: gana visita", "match_result", "away", 0, 2, SelectionWon, nil},

		// Más/menos de 2.5 goles: el borde está entre 2 y 3 goles
		{"2-1 (3 goles): más gana", "total_goals_2_5", "over", 2, 1, SelectionWon, nil},
		{"2-1 (3 goles): menos pierde", "total_goals_2_5", "under", 2, 1, SelectionLost, nil},
		{"1-1 (2 goles): menos gana", "total_goals_2_5", "under", 1, 1, SelectionWon, nil},
		{"1-1 (2 goles): más pierde", "total_goals_2_5", "over", 1, 1, SelectionLost, nil},

		// Errores
		{"marcador negativo", "match_result", "home", -1, 0, "", ErrInvalidScore},
		{"mercado desconocido", "corners", "over", 1, 0, "", ErrUnknownMarket},
		{"código que no es de ese mercado", "match_result", "over", 1, 0, "", ErrUnknownOutcome},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ResolveSelection(tt.market, tt.code, tt.home, tt.away)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("error = %v, se esperaba %v", err, tt.wantErr)
			}
			if got != tt.want {
				t.Errorf("resultado = %q, se esperaba %q", got, tt.want)
			}
		})
	}
}

func TestSettleBet(t *testing.T) {
	won := func(odds int64) SettledLeg { return SettledLeg{OddsMilli: odds, Result: SelectionWon} }
	lost := func(odds int64) SettledLeg { return SettledLeg{OddsMilli: odds, Result: SelectionLost} }
	pending := func(odds int64) SettledLeg { return SettledLeg{OddsMilli: odds, Result: SelectionPending} }
	void := func(odds int64) SettledLeg { return SettledLeg{OddsMilli: odds, Result: SelectionVoid} }

	tests := []struct {
		name       string
		stake      int64
		legs       []SettledLeg
		wantStatus BetStatus
		wantPayout int64
	}{
		{"simple ganada: S/ 20 a 2.10", 2_000, []SettledLeg{won(2_100)}, BetWon, 4_200},
		{"simple perdida", 2_000, []SettledLeg{lost(2_100)}, BetLost, 0},
		{"simple pendiente", 2_000, []SettledLeg{pending(2_100)}, BetPending, 0},
		{"combinada ganada: 2.10 × 1.80", 2_000, []SettledLeg{won(2_100), won(1_800)}, BetWon, 7_560},
		{"combinada: una ganada y otra pendiente", 2_000, []SettledLeg{won(2_100), pending(1_800)}, BetPending, 0},
		{"combinada: una perdida y otra pendiente", 2_000, []SettledLeg{lost(2_100), pending(1_800)}, BetLost, 0},
		{"combinada: ganada + anulada", 2_000, []SettledLeg{won(2_100), void(1_800)}, BetWon, 4_200},
		{"combinada: perdida + anulada", 2_000, []SettledLeg{lost(2_100), void(1_800)}, BetLost, 0},
		{"todas anuladas: se devuelve el monto", 2_000, []SettledLeg{void(2_100), void(1_800)}, BetVoid, 2_000},
		{"redondeo hacia abajo: 1.333 × 1.333", 100, []SettledLeg{won(1_333), won(1_333)}, BetWon, 177},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := SettleBet(tt.stake, tt.legs)
			if err != nil {
				t.Fatalf("error inesperado: %v", err)
			}
			if got.Status != tt.wantStatus || got.PayoutCents != tt.wantPayout {
				t.Errorf("= %s / %d, se esperaba %s / %d", got.Status, got.PayoutCents, tt.wantStatus, tt.wantPayout)
			}
		})
	}
}

func TestSettleBet_SinSelecciones(t *testing.T) {
	if _, err := SettleBet(2_000, nil); !errors.Is(err, ErrNoSelections) {
		t.Errorf("error = %v, se esperaba ErrNoSelections", err)
	}
}
