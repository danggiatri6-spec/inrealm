package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/health"
	"github.com/danggiatri6-spec/inrealm/internal/identity"
	"github.com/danggiatri6-spec/inrealm/internal/platform"
	"github.com/danggiatri6-spec/inrealm/internal/scenedelivery"
	"github.com/danggiatri6-spec/inrealm/internal/terrain"
	"github.com/danggiatri6-spec/inrealm/internal/world"
)

func main() {
	addr := os.Getenv("INREALM_HTTP_ADDR")
	if addr == "" { addr = ":8080" }
	var db *sql.DB
	var runtimeHub *world.PresenceHub
	var runtimeFanout *world.PostgresRuntimeTransientFanout
	var fanoutReady chan struct{}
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
	oidcIssuer := os.Getenv("INREALM_OIDC_ISSUER")
	oidcClientID := os.Getenv("INREALM_OIDC_CLIENT_ID")
	oidcProvidersJSON := os.Getenv("INREALM_OIDC_PROVIDERS")
	oidcClientSecret := os.Getenv("INREALM_OIDC_CLIENT_SECRET")
	oidcRedirectURL := os.Getenv("INREALM_OIDC_REDIRECT_URL")
	deviceClientID := strings.TrimSpace(os.Getenv("INREALM_DEVICE_CLIENT_ID"))
	publicBaseURL := strings.TrimSpace(os.Getenv("INREALM_PUBLIC_BASE_URL"))
	devAuth := os.Getenv("INREALM_DEV_AUTH") == "true"
	if err := validateDeviceAuthorizationConfig(deviceClientID, publicBaseURL, oidcIssuer, oidcClientID, oidcClientSecret, oidcRedirectURL); err != nil { log.Fatal(err) }
	if (strings.TrimSpace(oidcClientSecret) == "") != (strings.TrimSpace(oidcRedirectURL) == "") {
		log.Fatal("INREALM_OIDC_CLIENT_SECRET and INREALM_OIDC_REDIRECT_URL must be configured together")
	}
	if (strings.TrimSpace(oidcClientSecret) != "" || strings.TrimSpace(oidcRedirectURL) != "") && (strings.TrimSpace(oidcIssuer) == "" || strings.TrimSpace(oidcClientID) == "") {
		log.Fatal("primary OAuth client credentials require INREALM_OIDC_ISSUER and INREALM_OIDC_CLIENT_ID")
	}
	if strings.TrimSpace(oidcProvidersJSON) != "" && (strings.TrimSpace(oidcIssuer) == "" || strings.TrimSpace(oidcClientID) == "") {
		log.Fatal("INREALM_OIDC_PROVIDERS requires the primary INREALM_OIDC_ISSUER and INREALM_OIDC_CLIENT_ID")
	}
	if (oidcIssuer != "" || oidcClientID != "") && db == nil {
		log.Fatal("OIDC authentication requires DATABASE_URL")
	}
	if (oidcIssuer != "" || oidcClientID != "") && devAuth {
		log.Fatal("INREALM_DEV_AUTH cannot be enabled together with production OIDC authentication")
	}
	var oauthStateCipher *identity.OAuthStateCipher
	if db != nil {
		var resolver identity.Resolver
		var oidcLinkRegistry *identity.OIDCProviderRegistry
		var oidcIdentityStore identity.IdentityStore
		var sessionStore identity.SessionStore
		if oidcIssuer != "" || oidcClientID != "" {
			oidcCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			oidcResolver, err := identity.NewOIDCResolver(oidcCtx, oidcIssuer, oidcClientID, identity.SQLIdentityStore{DB: db})
			cancel()
			if err != nil { log.Fatalf("OIDC authentication configuration failed: %v", err) }
			resolver = oidcResolver
			oidcIdentityStore = identity.SQLIdentityStore{DB: db}
			sessionStore = identity.SQLSessionStore{DB: db}
			providerConfigs := []identity.OIDCProviderConfig{{Key: "primary", Issuer: oidcIssuer, ClientID: oidcClientID, ClientSecret: oidcClientSecret, RedirectURL: oidcRedirectURL}}
			if strings.TrimSpace(oidcProvidersJSON) != "" {
				if err := json.Unmarshal([]byte(oidcProvidersJSON), &providerConfigs); err != nil {
					log.Fatalf("INREALM_OIDC_PROVIDERS must be a JSON array: %v", err)
				}
				hasPrimary := false
				for _, config := range providerConfigs {
					if config.Issuer == oidcIssuer && config.ClientID == oidcClientID {
						if config.Key != "primary" { log.Fatal("the primary OIDC issuer must use provider key primary") }
						if strings.TrimSpace(config.ClientSecret) == "" { config.ClientSecret = oidcClientSecret }
						if strings.TrimSpace(config.RedirectURL) == "" { config.RedirectURL = oidcRedirectURL }
						hasPrimary = true
					}
				}
				if !hasPrimary { providerConfigs = append(providerConfigs, identity.OIDCProviderConfig{Key:"primary", Issuer:oidcIssuer, ClientID:oidcClientID, ClientSecret:oidcClientSecret, RedirectURL:oidcRedirectURL}) }
			}
			oauthCodeFlowEnabled := false
			primaryOAuthCodeFlowEnabled := false
			for _, config := range providerConfigs {
				if strings.TrimSpace(config.ClientSecret) != "" && strings.TrimSpace(config.RedirectURL) != "" {
					oauthCodeFlowEnabled = true
					if config.Key == "primary" {
						primaryOAuthCodeFlowEnabled = true
					}
				}
			}
			if deviceClientID != "" && !primaryOAuthCodeFlowEnabled {
				log.Fatal("native Viewer device authorization requires the primary OIDC provider client secret and redirect URL")
			}
			if oauthCodeFlowEnabled {
				var cipherErr error
				oauthStateCipher, cipherErr = identity.NewOAuthStateCipherFromBase64(os.Getenv("INREALM_OAUTH_STATE_ENCRYPTION_KEY"))
				if cipherErr != nil {
					log.Fatalf("OAuth authorization-code flow requires a valid INREALM_OAUTH_STATE_ENCRYPTION_KEY: %v", cipherErr)
				}
			}
			registryCtx, registryCancel := context.WithTimeout(context.Background(), 30*time.Second)
			registry, registryErr := identity.NewOIDCProviderRegistry(registryCtx, providerConfigs)
			registryCancel()
			if registryErr != nil { log.Fatalf("OIDC provider registry configuration failed: %v", registryErr) }
			oidcLinkRegistry = registry
			log.Printf("OIDC authentication configured for issuer %s", oidcIssuer)
		} else if devAuth {
			resolver = identity.DevHeaderResolver{}
			log.Printf("WARNING: development header authentication is enabled; do not expose this server publicly")
		}
		authResolver := identity.MultiResolver{Resolvers: []identity.Resolver{identity.SessionResolver{Store: sessionStore}, resolver}}
		auth := identity.Authenticator{Resolver: authResolver}
		if oidcLinkRegistry != nil {
			identity.IdentityLinkHandler{
				Registry: oidcLinkRegistry,
				Store: oidcIdentityStore,
			}.Register(mux, auth)
			var deviceAuthorizations identity.DeviceAuthorizationStore
			if deviceClientID != "" {
				deviceAuthorizations = identity.SQLDeviceAuthorizationStore{DB: db}
				identity.DeviceAuthorizationHandler{
					Store: deviceAuthorizations,
					ClientID: deviceClientID,
					PublicBaseURL: publicBaseURL,
				}.Register(mux)
			}
			identity.OAuthLoginHandler{
				Registry: oidcLinkRegistry,
				States: identity.SQLOAuthLoginStateStore{DB: db, Cipher: oauthStateCipher},
				Identities: oidcIdentityStore,
				Sessions: sessionStore,
				DeviceAuthorizations: deviceAuthorizations,
			}.Register(mux)
		}
		if sessionStore != nil {
			sessionAuth := identity.Authenticator{Resolver: identity.SessionResolver{Store: sessionStore}}
			identity.SessionLogoutHandler{Sessions: sessionStore}.Register(mux, sessionAuth)
			if rotating, ok := sessionStore.(identity.RefreshSessionStore); ok {
				identity.RefreshTokenHandler{Store: rotating}.Register(mux)
			}
			if management, ok := sessionStore.(identity.SessionManagementStore); ok {
				identity.SessionManagementHandler{Store: management}.Register(mux, sessionAuth)
			}
		}
		store := world.SQLStore{DB: db}
		world.Handler{Store: store}.Register(mux, auth)
		world.CreatorSceneProjectsHandler{Store: world.SQLCreatorSceneProjectStore{DB: db}}.Register(mux, auth)
		creatorAssetRoot := strings.TrimSpace(os.Getenv("INREALM_CREATOR_ASSET_ROOT"))
		if creatorAssetRoot != "" {
			creatorAssets, assetErr := world.NewCreatorAssetsHandler(creatorAssetRoot, world.SQLCreatorAssetStore{DB: db})
			if assetErr != nil { log.Fatalf("Creator asset storage configuration failed: %v", assetErr) }
			creatorAssets.Register(mux, auth)
			log.Printf("owner-authenticated Creator asset upload enabled")
		} else {
			log.Printf("Creator asset upload disabled: INREALM_CREATOR_ASSET_ROOT is not configured")
		}
		world.SceneDeploymentsHandler{Store: world.SQLSceneDeploymentStore{DB: db}}.Register(mux, auth)
		world.SceneClaimsHandler{Store: world.SQLStore{DB: db}}.Register(mux, auth)
		
		runtimeHub = world.NewPresenceHub()
		runtimeHub.EnableDurableEventDispatch()
		world.LandHandler{Store: world.SQLLandStore{DB: db, Hub: runtimeHub}}.Register(mux, auth)
		world.LandRezHandler{Store: world.SQLLandStore{DB: db, Hub: runtimeHub}}.Register(mux, auth)
		fanoutReady = make(chan struct{})
		runtimeFanout = &world.PostgresRuntimeTransientFanout{DSN: dsn, Hub: runtimeHub, Ready: fanoutReady}
		terrain.Handler{Store: terrain.SQLStore{DB: db}, Replicator: world.TerrainReplication{DB: db, Hub: runtimeHub}}.Register(mux, auth)
		world.MembersHandler{Store: store}.Register(mux, auth)
		world.ScenePackagesHandler{Worlds: store, Packages: store}.Register(mux, auth)

		var sceneGrantSigner *world.SceneGrantSigner
		if signingKey := strings.TrimSpace(os.Getenv("INREALM_SCENE_GRANT_SIGNING_KEY")); signingKey != "" {
			var signerErr error
			sceneGrantSigner, signerErr = world.NewSceneGrantSignerFromBase64(signingKey)
			if signerErr != nil {
				log.Fatalf("scene download grant signing key is invalid: %v", signerErr)
			}
			log.Printf("short-lived scene download grants enabled; publish the derived Ed25519 public key to the private delivery origin")
		}
		world.SceneDownloadGrantHandler{Worlds: store, Packages: store, Signer: sceneGrantSigner}.Register(mux, auth)
		world.SceneDeploymentRuntimeHandler{Store: store, Signer: sceneGrantSigner}.Register(mux, auth)
		world.RuntimeHandler{Store: store, Audio: store, Hub: runtimeHub, Fanout: runtimeFanout}.Register(mux, auth)
		world.EntityHandler{Store: store, Hub: runtimeHub}.Register(mux, auth)
		if quarantineRoot := strings.TrimSpace(os.Getenv("INREALM_SCENE_QUARANTINE_ROOT")); quarantineRoot != "" {
			uploadHandler, uploadErr := scenedelivery.NewUploadHandler(quarantineRoot, scenedelivery.SQLUploadStore{DB: db})
			if uploadErr != nil { log.Fatalf("scene upload quarantine configuration failed: %v", uploadErr) }
			uploadHandler.Register(mux, auth)
			log.Printf("owner-authenticated scene upload quarantine intake enabled")
		}
	}
	stopCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if db != nil && runtimeHub != nil {
		fanoutErr := make(chan error, 1)
		go func() { fanoutErr <- runtimeFanout.Run(stopCtx) }()
		select {
		case <-fanoutReady:
			log.Printf("cross-node runtime presence/avatar fanout is listening")
		case err := <-fanoutErr:
			log.Fatalf("runtime transient fanout startup failed: %v", err)
		case <-time.After(10 * time.Second):
			log.Fatal("runtime transient fanout did not initialize within 10 seconds")
		case <-stopCtx.Done():
			return
		}
		go func() {
			if err := <-fanoutErr; err != nil && !errors.Is(err, context.Canceled) {
				log.Fatalf("runtime transient fanout stopped unexpectedly: %v", err)
			}
		}()
		snapshotScheduler := world.RuntimeSnapshotScheduler{
			DB: db,
			Store: world.SQLStore{DB: db},
			Interval: 5 * time.Minute,
			MinimumEvents: 250,
			BatchSize: 25,
		}
		go func() {
			if err := snapshotScheduler.Run(stopCtx); err != nil && !errors.Is(err, context.Canceled) {
				log.Fatalf("runtime snapshot scheduler stopped unexpectedly: %v", err)
			}
		}()
		if strings.EqualFold(strings.TrimSpace(os.Getenv("INREALM_RUNTIME_EVENT_RETENTION_ENABLED")), "true") {
			retentionWorker := world.RuntimeEventRetentionWorker{
				DB: db,
				Store: world.SQLStore{DB: db},
				Interval: 10 * time.Minute,
				BatchSize: 25,
			}
			go func() {
				if err := retentionWorker.Run(stopCtx); err != nil && !errors.Is(err, context.Canceled) {
					log.Fatalf("runtime event retention worker stopped unexpectedly: %v", err)
				}
			}()
			log.Printf("runtime event retention worker enabled; pruning is gated by snapshot, active-session ACK and all-node dispatcher watermarks")
		}
		nodePrefix := strings.TrimSpace(os.Getenv("INREALM_NODE_ID"))
		if nodePrefix == "" {
			hostname, hostErr := os.Hostname()
			if hostErr != nil || strings.TrimSpace(hostname) == "" { hostname = "inrealm" }
			nodePrefix = hostname
		}
		// A fresh boot nonce prevents a restarted process (including one that
		// reuses the same PID) from inheriting a stale durable-dispatch cursor.
		var bootID [16]byte
		if _, err := rand.Read(bootID[:]); err != nil {
			log.Fatalf("generate runtime dispatcher boot ID: %v", err)
		}
		nodeID := nodePrefix + "-" + strconv.Itoa(os.Getpid()) + "-" + hex.EncodeToString(bootID[:])
		ready := make(chan struct{})
		dispatcherErr := make(chan error, 1)
		dispatcher := world.RuntimeEventDispatcher{DB: db, Hub: runtimeHub, NodeID: nodeID, Ready: ready}
		go func() { dispatcherErr <- dispatcher.Run(stopCtx) }()
		select {
		case <-ready:
			log.Printf("durable runtime event dispatcher initialized for node %s", nodeID)
			go func() {
				if err := <-dispatcherErr; err != nil && !errors.Is(err, context.Canceled) {
					log.Fatalf("runtime event dispatcher stopped unexpectedly: %v", err)
				}
			}()
		case err := <-dispatcherErr:
			log.Fatalf("runtime event dispatcher startup failed: %v", err)
		case <-time.After(15 * time.Second):
			log.Fatal("runtime event dispatcher did not initialize within 15 seconds")
		case <-stopCtx.Done():
			return
		}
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
	<-stopCtx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdownCtx); err != nil { log.Printf("graceful shutdown failed: %v", err) }
}
