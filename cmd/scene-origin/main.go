package main

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/scenedelivery"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func main() {
	root := strings.TrimSpace(os.Getenv("INREALM_SCENE_STORAGE_ROOT"))
	if root == "" { log.Fatal("INREALM_SCENE_STORAGE_ROOT is required") }
	encoded := strings.TrimSpace(os.Getenv("INREALM_SCENE_GRANT_PUBLIC_KEY"))
	if encoded == "" { log.Fatal("INREALM_SCENE_GRANT_PUBLIC_KEY is required") }
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil { key, err = base64.RawStdEncoding.DecodeString(encoded) }
	if err != nil || len(key) != ed25519.PublicKeySize { log.Fatal("INREALM_SCENE_GRANT_PUBLIC_KEY must be a base64 Ed25519 public key") }
	dsn := strings.TrimSpace(os.Getenv("DATABASE_URL"))
	if dsn == "" { log.Fatal("DATABASE_URL is required for online scene grant revocation checks") }
	startupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	db, err := platform.OpenDatabase(startupCtx, dsn)
	cancel()
	if err != nil { log.Fatalf("connect scene grant registry: %v", err) }
	defer db.Close()
	handler, err := scenedelivery.NewHandlerWithRegistry(root, ed25519.PublicKey(key), world.SQLStore{DB: db})
	if err != nil { log.Fatalf("configure scene origin: %v", err) }
	mux := http.NewServeMux()
	handler.Register(mux)
	addr := strings.TrimSpace(os.Getenv("INREALM_SCENE_ORIGIN_ADDR"))
	if addr == "" { addr = ":8090" }
	server := &http.Server{Addr: addr, Handler: mux, ReadHeaderTimeout: 5*time.Second, IdleTimeout: 60*time.Second}
	log.Printf("private scene origin listening on %s", addr)
	if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) { log.Fatal(err) }
}
