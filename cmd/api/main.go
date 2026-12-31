// Command api runs the food ordering HTTP API.
//
//	api                                             serve
//	api seed                                        add sample restaurants and FAQs
//	api create-user -role owner -email E -name N    add staff; password from USER_PASSWORD
package main

import (
	"cmp"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"slices"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/karthik2296/FoodOrdering/internal/api"
	"github.com/karthik2296/FoodOrdering/internal/store"
)

// Cloud Run sets K_SERVICE in every service.
var onCloudRun = os.Getenv("K_SERVICE") != ""

// cloudLogging renames slog's fields to the ones Google Cloud Logging reads.
func cloudLogging(groups []string, a slog.Attr) slog.Attr {
	if len(groups) == 0 {
		switch a.Key {
		case slog.LevelKey:
			a.Key = "severity"
			if a.Value.Any() == slog.LevelWarn {
				a.Value = slog.StringValue("WARNING")
			}
		case slog.MessageKey:
			a.Key = "message"
		}
	}
	return a
}

func main() {
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	if onCloudRun {
		log = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{ReplaceAttr: cloudLogging}))
	}
	if err := run(log); err != nil {
		log.Error("stopped", "err", err)
		os.Exit(1)
	}
}

func run(log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	databaseURL := os.Getenv("DATABASE_URL")
	if databaseURL == "" {
		return errors.New("DATABASE_URL is required")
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
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "seed":
			return st.Seed(ctx)
		case "create-user":
			return createUser(ctx, st, os.Args[2:])
		default:
			return fmt.Errorf("unknown command %q; use seed or create-user", os.Args[1])
		}
	}
	if email := os.Getenv("ADMIN_EMAIL"); email != "" {
		if err := ensureAdmin(ctx, st, email, os.Getenv("ADMIN_PASSWORD")); err != nil {
			return fmt.Errorf("create admin: %w", err)
		}
	}

	agentKey := os.Getenv("AGENT_API_KEY")
	if agentKey != "" && len(agentKey) < 32 {
		return errors.New("AGENT_API_KEY must be at least 32 characters; openssl rand -hex 32 makes one")
	}

	srv := &http.Server{
		Addr:              ":" + cmp.Or(os.Getenv("PORT"), "8080"),
		Handler:           api.New(st, log, api.Options{AgentKey: agentKey, BehindProxy: onCloudRun}),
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

func createUser(ctx context.Context, st *store.Store, args []string) error {
	fs := flag.NewFlagSet("create-user", flag.ContinueOnError)
	role := fs.String("role", "", "owner, driver or admin")
	rawEmail := fs.String("email", "", "email address")
	name := fs.String("name", "", "display name")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if !slices.Contains([]string{store.RoleOwner, store.RoleDriver, store.RoleAdmin}, *role) {
		return errors.New("-role must be owner, driver or admin")
	}
	if *name == "" {
		return errors.New("-name is required")
	}
	email, err := api.NormalizeEmail(*rawEmail)
	if err != nil {
		return err
	}
	hash, err := api.HashPassword(os.Getenv("USER_PASSWORD"))
	if err != nil {
		return fmt.Errorf("USER_PASSWORD: %w", err)
	}
	_, err = st.CreateUser(ctx, email, *name, hash, *role)
	return err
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
