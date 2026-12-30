// Command api runs the food ordering HTTP API.
package main

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/karthik2296/FoodOrdering/internal/api"
	"github.com/karthik2296/FoodOrdering/internal/store"
)

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if err := run(log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	databaseURL, secret := os.Getenv("DATABASE_URL"), os.Getenv("JWT_SECRET")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
	}
	if len(secret) < 32 {
		return errors.New("JWT_SECRET is required and must be at least 32 characters")
	}

	db, err := pgxpool.New(ctx, databaseURL)
	if err != nil {
		return err
	}
	defer db.Close()
	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		return fmt.Errorf("migrate database: %w", err)
	}
	if email := os.Getenv("ADMIN_EMAIL"); email != "" {
		if err := ensureAdmin(ctx, st, email, os.Getenv("ADMIN_PASSWORD")); err != nil {
			return fmt.Errorf("create admin: %w", err)
		}
	}

	srv := &http.Server{
		Addr:              ":" + cmp.Or(os.Getenv("PORT"), "8080"),
		Handler:           api.New(st, secret, log),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       time.Minute,
	}
	failed := make(chan error, 1)
	go func() { failed <- srv.ListenAndServe() }()
	log.Info("listening", "addr", srv.Addr)

	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		log.Info("shutting down")
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}

func ensureAdmin(ctx context.Context, st *store.Store, email, password string) error {
	email, err := api.NormalizeEmail(email)
	if err != nil {
		return err
	}
	hash, err := api.HashPassword(password)
	if err != nil {
		return err
	}
	return st.EnsureAdmin(ctx, email, hash)
}
