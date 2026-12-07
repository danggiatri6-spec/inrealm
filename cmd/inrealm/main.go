package main

import (
	"log"
	"net/http"
	"os"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/health"
)

func main() {
	addr := os.Getenv("INREALM_HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}

	mux := http.NewServeMux()
	health.Register(mux)

	server := &http.Server{
		Addr:              addr,
		Handler:           mux,
		ReadHeaderTimeout: 5 * time.Second,
	}

	log.Printf("InRealm backend listening on %s", addr)
	if err := server.ListenAndServe(); err != nil && err != http.ErrServerClosed {
		log.Fatalf("http server failed: %v", err)
	}
}
