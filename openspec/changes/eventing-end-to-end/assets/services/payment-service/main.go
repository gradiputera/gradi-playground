// Command payment-service serves the payment-service HTTP API.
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

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/gradiputera/gradi-playground/services/payment-service/internal/auth"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/httpapi"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/migrations"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/payments"
	"github.com/gradiputera/gradi-playground/services/payment-service/internal/servicetoken"
)

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	if err := run(); err != nil {
		slog.Error("payment-service stopped", "error", err.Error())
		os.Exit(1)
	}
}

func run() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	databaseURL := os.Getenv("DATABASE_URL")
	supabaseURL := os.Getenv("SUPABASE_URL")
	ledgerURL := os.Getenv("LEDGER_URL")
	privateKey := os.Getenv("SERVICE_TOKEN_PRIVATE_KEY")
	if databaseURL == "" || supabaseURL == "" || ledgerURL == "" || privateKey == "" {
		return errors.New("DATABASE_URL, SUPABASE_URL, LEDGER_URL and SERVICE_TOKEN_PRIVATE_KEY must be set")
	}
	signer, err := servicetoken.NewSigner(privateKey)
	if err != nil {
		return err
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "80"
	}

	migrateCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	err = migrations.Up(migrateCtx, databaseURL)
	cancel()
	if err != nil {
		return err
	}
	slog.Info("migrations applied")

	pool, err := newPool(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()

	verifier, err := auth.NewJWKSVerifier(ctx, supabaseURL)
	if err != nil {
		return err
	}

	service := &payments.Service{
		Store: &payments.PgStore{Pool: pool},
		Ledger: &payments.HTTPLedger{
			BaseURL: ledgerURL,
			Signer:  signer,
			Client:  &http.Client{}, // each call is bounded by payments.LedgerTimeout
		},
	}

	server := &http.Server{
		Addr:              net.JoinHostPort("", port),
		Handler:           httpapi.NewHandler(verifier.Middleware, service),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       60 * time.Second,
		MaxHeaderBytes:    16 << 10,
	}
	serveErr := make(chan error, 1)
	go func() {
		slog.Info("listening", "port", port)
		serveErr <- server.ListenAndServe()
	}()

	select {
	case err := <-serveErr:
		return err
	case <-ctx.Done():
	}
	// Vercel sends SIGTERM and allows 30 seconds; finish in-flight requests within 20.
	shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancelShutdown()
	if err := server.Shutdown(shutdownCtx); err != nil {
		return err
	}
	slog.Info("shut down")
	return nil
}

// newPool opens a small connection pool and checks it within 10 seconds. A few connections are
// enough for one container on Vercel and stay well within the Supabase Free connection limit.
func newPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	config, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("database url: %w", err)
	}
	config.MaxConns = 4
	pool, err := pgxpool.NewWithConfig(ctx, config)
	if err != nil {
		return nil, fmt.Errorf("database pool: %w", err)
	}
	pingCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := pool.Ping(pingCtx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to database: %w", err)
	}
	return pool, nil
}
