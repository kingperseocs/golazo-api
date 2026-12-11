// El worker liquida apuestas: lee mensajes de SQS y llama a SettleBet.
// Es un programa aparte de la API: se ejecuta con "go run ./cmd/worker".
package main

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/signal"
	"strconv"
	"syscall"

	"github.com/joho/godotenv"

	"github.com/kingperseocs/reyperseobet-backend/internal/platform/postgres"
	"github.com/kingperseocs/reyperseobet-backend/internal/platform/queue"
	"github.com/kingperseocs/reyperseobet-backend/internal/repository"
)

func main() {
	logger := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(logger); err != nil {
		logger.Error("el worker terminó con error", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	// 1. Configuración.
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	databaseURL := os.Getenv("DATABASE_URL")
	queueURL := os.Getenv("SETTLEMENT_QUEUE_URL")
	if databaseURL == "" || queueURL == "" {
		return errors.New("faltan DATABASE_URL o SETTLEMENT_QUEUE_URL")
	}
	region := os.Getenv("AWS_REGION")
	if region == "" {
		region = "us-east-1"
	}
	workers := 5
	if raw := os.Getenv("WORKER_CONCURRENCY"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1 {
			return errors.New("WORKER_CONCURRENCY debe ser un número entero mayor que 0")
		}
		workers = n
	}

	// 2. Ctrl+C (o la señal de apagado de Docker/AWS) cancela este contexto.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// 3. Dependencias.
	pool, err := postgres.NewPool(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	sqsClient, err := queue.NewSQSClient(ctx, queue.Config{Region: region, Endpoint: os.Getenv("SQS_ENDPOINT")})
	if err != nil {
		return err
	}

	settlements := repository.NewSettlementPostgres(pool)

	// 4. Qué hacer con cada mensaje: liquidar la apuesta (el mismo SettleBet de la Fase 2).
	handler := func(ctx context.Context, msg queue.SettleBetMessage) error {
		result, err := settlements.SettleBet(ctx, msg.BetID)
		if err != nil {
			return err
		}
		logger.Info("apuesta procesada", "bet_id", msg.BetID, "status", result.Status, "payout_cents", result.PayoutCents)
		return nil
	}

	// 5. Arrancar. Run bloquea hasta Ctrl+C y luego espera a los workers.
	logger.Info("worker de liquidación iniciado", "workers", workers)
	queue.NewConsumer(sqsClient, queueURL, workers, handler, logger).Run(ctx)
	return nil
}
