package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/health"
	"github.com/danggiatri6-spec/inrealm/internal/identity"
	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func main() {
	addr := os.Getenv("INREALM_HTTP_ADDR")
	if addr == "" { addr = ":8080" }
	var db *sql.DB
	dsn := os.Getenv("DATABASE_URL")
	if dsn != "" {
		startupCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		opened, err := platform.OpenDatabase(startupCtx, dsn)
		if err != nil { cancel(); log.Fatalf("database startup failed: %v", err) }
		if err := platform.Migrate(startupCtx, opened); err != nil {
			cancel(); _ = opened.Close(); log.Fatalf("database migration failed: %v", err)
		}
		cancel()
		db = opened
		defer db.Close()
		log.Printf("PostgreSQL connected and migrations applied")
	}
	mux := http.NewServeMux()
	health.Register(mux, func() error {
		if db == nil { return errors.New("DATABASE_URL is not configured") }
		return db.Ping()
	})
	if db != nil {
		var resolver identity.Resolver
		if os.Getenv("INREALM_DEV_AUTH") == "true" {
			resolver = identity.DevHeaderResolver{}
			log.Printf("WARNING: development header authentication is enabled; do not expose this server publicly")
		}
		auth := identity.Authenticator{Resolver: resolver}
		store := world.SQLStore{DB: db}
		world.Handler{Store: store}.Register(mux, auth)
		world.MembersHandler{Store: store}.Register(mux, auth)
	}
	server := &http.Server{
		Addr: addr, Handler: mux,
		ReadHeaderTimeout: 5 * time.Second,
		IdleTimeout: 60 * time.Second,
	}
	go func() {
		log.Printf("InRealm backend listening on %s", addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("http server failed: %v", err)
		}
	}()
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	<-stopCtx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil { log.Printf("graceful shutdown failed: %v", err) }
}
