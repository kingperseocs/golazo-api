package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/joho/godotenv"

	"github.com/kingperseocs/reyperseobet-backend/internal/handler"
	"github.com/kingperseocs/reyperseobet-backend/internal/platform/password"
	"github.com/kingperseocs/reyperseobet-backend/internal/platform/postgres"
	"github.com/kingperseocs/reyperseobet-backend/internal/platform/queue"
	"github.com/kingperseocs/reyperseobet-backend/internal/platform/token"
	"github.com/kingperseocs/reyperseobet-backend/internal/repository"
	"github.com/kingperseocs/reyperseobet-backend/internal/service"
)

func main() {

	looger := slog.New(slog.NewJSONHandler(os.Stdout, nil))

	if err := run(looger); err != nil {
		looger.Error("la aplicación terminó con error", "error", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {

	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("leer .env :%w", err)
	}

	// validamos que entre las variables de entorno
	env := os.Getenv("APP_ENV")
	if env == "" {
		env = "development"
	}

	port := os.Getenv("HTTP_PORT")
	if port == "" {
		port = "8080"
	}

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DARABASE_URL es Obligatorio")
	}

	jwtSecret := os.Getenv("JWT_SECRET")
	if jwtSecret == "" {
		return errors.New("JWT_SECRET es obligatorio")
	}
	adminKey := os.Getenv("ADMIN_API_KEY")
	if adminKey != "" && len(adminKey) < 32 {
		return errors.New("ADMIN_API_KEY debe tener al menos 32 caracteres")
	}

	queueURL := os.Getenv("SETTLEMENT_QUEUE_URL")
	if adminKey != "" && queueURL == "" {
		return errors.New("SETTLEMENT_QUEUE_URL es obligatoria si ADMIN_API_KEY está definida")
	}
	awsRegion := os.Getenv("AWS_REGION")
	if awsRegion == "" {
		awsRegion = "us-east-1"
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := postgres.NewPool(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	logger.Info("conectado a POSTGRESQL")

	hasher := password.NewBcryptHasher(12)

	tokens, err := token.NewJWTManager(jwtSecret, 15*time.Minute)
	if err != nil {
		return err
	}

	dummyHash, err := hasher.Hash("contraseña-que-nadie-usaparaparaigualartiempos")
	if err != nil {
		return fmt.Errorf("generar hash false: %w", err)
	}

	requireAuth := handler.RequireAuth(tokens, logger)

	userRepo := repository.NewUserPostgres(pool)
	userService := service.NewUserService(userRepo, hasher)
	userHandler := handler.NewUserHandler(userService, logger)

	authService := service.NewAuthService(userRepo, hasher, tokens, dummyHash)
	authHandler := handler.NewAuthHanlder(authService, logger)

	walletRepo := repository.NewWalletPostgres(pool)
	walletService := service.NewWalletService(walletRepo)
	walletHandler := handler.NewWalletHandler(walletService, logger)

	betRepo := repository.NewBetPostgres(pool)
	betService := service.NewBetService(betRepo)
	betHandler := handler.NewBetHandler(betService, logger)

	eventRepo := repository.NewEventPostgres(pool)
	eventService := service.NewEventService(eventRepo)
	eventHandler := handler.NewEventHandler(eventService, logger)

	settlementRepo := repository.NewSettlementPostgres(pool)
	sqsClient, err := queue.NewSQSClient(ctx, queue.Config{Region: awsRegion, Endpoint: os.Getenv("SQS_ENDPOINT")})
	if err != nil {
		return nil
	}
	settlementPublisher := queue.NewPublisher(sqsClient, queueURL)
	settlementService := service.NewSettlementService(settlementRepo, settlementPublisher, logger)
	settlementHandler := handler.NewSettlementHandler(settlementService, logger)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", handler.HealthCheck)
	mux.HandleFunc("POST /users", userHandler.Register)
	mux.HandleFunc("POST /auth/login", authHandler.Login)
	//---
	mux.Handle("GET /wallets/me", requireAuth(http.HandlerFunc(walletHandler.Me)))
	mux.Handle("POST /wallets/{id}/deposits", requireAuth(http.HandlerFunc(walletHandler.Deposit)))
	mux.Handle("POST /wallets/{id}/withdrawals", requireAuth(http.HandlerFunc(walletHandler.Withdraw)))
	mux.Handle("GET /wallets/me/transactions", requireAuth(http.HandlerFunc(walletHandler.MyTransactions)))
	// --
	mux.Handle("POST /bets", requireAuth(http.HandlerFunc(betHandler.PlaceBet)))

	mux.HandleFunc("GET /events", eventHandler.List)

	mux.Handle("GET /bets/me", requireAuth(http.HandlerFunc(betHandler.MyBets)))

	srv := &http.Server{
		Handler:      mux,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	listener, err := net.Listen("tcp", ":"+port)
	if err != nil {
		return fmt.Errorf("escuchar en el puerto %s: %w", port, err)
	}

	if adminKey == "" {
		logger.Warn("ADMIN_API_KEY vacía: la ruta de resultados está desactivada")
	} else {
		requireAdmin := handler.RequireAdminKey(adminKey, logger)
		mux.Handle("POST /events/{id}/result", requireAdmin(http.HandlerFunc(settlementHandler.RecordResult)))
	}

	logger.Info("servidor HTTP escuchando", "addr", listener.Addr().String(), "env", env)

	serverErr := make(chan error, 1)
	go func() {
		serverErr <- srv.Serve(listener)
	}()

	select {
	case err := <-serverErr:
		return fmt.Errorf("servidor HTTP: %w", err)
	case <-ctx.Done():
		logger.Info("señal recibida, apagando")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	if err := srv.Shutdown(shutdownCtx); err != nil {
		return fmt.Errorf("apagar servidor: %w", err)
	}

	logger.Info("servidor detenido correctamente")
	return nil
}
