package world

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const grantTestPackageID = "323e4567-e89b-42d3-a456-426614174000"

type grantTestStore struct {
	visible bool
	access ScenePackageAccess
	accessErr error
	info ScenePackageDownloadInfo
	infoErr error
	recorded *[]SceneDownloadGrantClaims
	recordErr error
	active bool
	activeErr error
}

func (f grantTestStore) Create(context.Context, string, CreateInput) (World, error) { return World{}, nil }
func (f grantTestStore) Get(context.Context, string, string) (World, error) {
	if !f.visible { return World{}, ErrNotFound }
	return World{ID:sceneTestWorldID, State:StateActive}, nil
}
func (f grantTestStore) List(context.Context, string) ([]World, error) { return nil, nil }
func (f grantTestStore) Update(context.Context, string, string, UpdateInput) (World, error) { return World{}, nil }
func (f grantTestStore) GetScenePackageAccess(context.Context, string, string, string) (ScenePackageAccess, error) {
	return f.access, f.accessErr
}
func (f grantTestStore) GetScenePackageDownloadInfo(context.Context, string, string) (ScenePackageDownloadInfo, error) {
	return f.info, f.infoErr
}

func (f grantTestStore) RecordSceneDownloadGrant(_ context.Context, claims SceneDownloadGrantClaims) error {
	if f.recordErr != nil { return f.recordErr }
	if f.recorded != nil { *f.recorded = append(*f.recorded, claims) }
	return nil
}

func (f grantTestStore) IsSceneDownloadGrantActive(context.Context, SceneDownloadGrantClaims, time.Time) (bool, error) {
	return f.active, f.activeErr
}


func grantTestHandler(worlds Store, packages SceneDownloadPackageStore, signer *SceneGrantSigner) http.Handler {
	mux := http.NewServeMux()
	SceneDownloadGrantHandler{
		Worlds:worlds, Packages:packages, Signer:signer,
		Now:func() time.Time { return time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC) },
	}.Register(mux, identity.Authenticator{Resolver:identity.DevHeaderResolver{}})
	return mux
}

func grantTestRequest(handler http.Handler) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/worlds/"+sceneTestWorldID+"/scenes/"+grantTestPackageID+"/download-grants", nil)
	req.Header.Set("X-InRealm-Dev-User-ID", sceneTestUserID)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestSceneDownloadGrantIssuesPackageScopedShortLivedToken(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := NewSceneGrantSigner(privateKey)
	if err != nil { t.Fatal(err) }
	var recorded []SceneDownloadGrantClaims
	store := grantTestStore{
		recorded:&recorded,
		visible:true,
		access:ScenePackageAccess{Allowed:true, Reason:"entitled"},
		info:ScenePackageDownloadInfo{
			ID:grantTestPackageID, WorldID:sceneTestWorldID, SceneID:"starter_forest",
			Version:"1.2.0", ManifestSHA256:strings.Repeat("a", 64),
		},
	}
	rec := grantTestRequest(grantTestHandler(store, store, signer))
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if rec.Header().Get("Cache-Control") != "no-store" { t.Fatalf("grant response must not be cached: %v", rec.Header()) }
	if strings.Contains(rec.Body.String(), "manifest_url") || strings.Contains(rec.Body.String(), "origin.example") {
		t.Fatalf("grant response leaked an origin URL: %s", rec.Body.String())
	}
	var response sceneDownloadGrantResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	claims, err := VerifySceneDownloadGrant(response.Token, publicKey, time.Date(2026, 12, 8, 12, 1, 0, 0, time.UTC))
	if err != nil { t.Fatalf("issued grant did not verify: %v", err) }
	if claims.Subject != sceneTestUserID || claims.WorldID != sceneTestWorldID ||
		claims.PackageID != grantTestPackageID || claims.SceneID != "starter_forest" ||
		claims.Version != "1.2.0" || claims.ManifestSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("grant claims do not match requested package: %#v", claims)
	}
	if claims.ExpiresAt-claims.IssuedAt != int64(sceneGrantTTL.Seconds()) {
		t.Fatalf("grant TTL is not bounded to five minutes: %#v", claims)
	}
	if len(recorded) != 1 || recorded[0].TokenID != claims.TokenID {
		t.Fatalf("issued token ID was not registered before response: %#v", recorded)
	}
}


func TestSceneDownloadGrantNeverOutlivesEntitlement(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := NewSceneGrantSigner(privateKey)
	if err != nil { t.Fatal(err) }
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	entitlementExpiry := now.Add(75 * time.Second)
	store := grantTestStore{
		visible:true,
		access:ScenePackageAccess{Allowed:true, Reason:"entitled", ExpiresAt:&entitlementExpiry},
		info:ScenePackageDownloadInfo{
			ID:grantTestPackageID, WorldID:sceneTestWorldID, SceneID:"starter_forest",
			Version:"1.2.0", ManifestSHA256:strings.Repeat("d", 64),
		},
	}
	rec := grantTestRequest(grantTestHandler(store, store, signer))
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	var response sceneDownloadGrantResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	claims, err := VerifySceneDownloadGrant(response.Token, publicKey, now.Add(time.Second))
	if err != nil { t.Fatalf("shortened grant did not verify: %v", err) }
	if claims.ExpiresAt-claims.IssuedAt != 75 {
		t.Fatalf("grant outlives or does not match entitlement expiry: %#v", claims)
	}
	if !response.ExpiresAt.Equal(time.Unix(claims.ExpiresAt, 0).UTC()) {
		t.Fatalf("response expiry differs from signed expiry: response=%s claims=%d", response.ExpiresAt, claims.ExpiresAt)
	}
}

func TestSceneDownloadGrantRejectsUnauthorizedOrUnavailableRequests(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := NewSceneGrantSigner(privateKey)
	if err != nil { t.Fatal(err) }
	base := grantTestStore{visible:true, access:ScenePackageAccess{Allowed:true},
		info:ScenePackageDownloadInfo{ID:grantTestPackageID, WorldID:sceneTestWorldID,
			SceneID:"forest", Version:"1", ManifestSHA256:strings.Repeat("b", 64)}}
	tests := []struct{name string; worlds Store; packages SceneDownloadPackageStore; signer *SceneGrantSigner; want int}{
		{"world not visible", grantTestStore{visible:false}, base, signer, http.StatusNotFound},
		{"entitlement required", base, grantTestStore{visible:true, access:ScenePackageAccess{Allowed:false}}, signer, http.StatusForbidden},
		{"package unavailable", base, grantTestStore{visible:true, access:ScenePackageAccess{Allowed:true}, infoErr:ErrNotFound}, signer, http.StatusNotFound},
		{"signing key absent", base, base, nil, http.StatusServiceUnavailable},
	}
	for _, tc := range tests { t.Run(tc.name, func(t *testing.T) {
		rec := grantTestRequest(grantTestHandler(tc.worlds, tc.packages, tc.signer))
		if rec.Code != tc.want { t.Fatalf("expected %d, got %d: %s", tc.want, rec.Code, rec.Body.String()) }
	}) }
	_ = publicKey
}

func TestVerifySceneDownloadGrantRejectsTamperingExpiryAndWrongAudience(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := NewSceneGrantSigner(privateKey)
	if err != nil { t.Fatal(err) }
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	claims := SceneDownloadGrantClaims{
		Issuer:sceneGrantIssuer, Audience:sceneGrantAudience, Subject:sceneTestUserID,
		WorldID:sceneTestWorldID, PackageID:grantTestPackageID, SceneID:"forest",
		Version:"1.0", ManifestSHA256:strings.Repeat("c", 64), Scope:sceneGrantScope,
		TokenID:"random-token-id", IssuedAt:now.Unix(), ExpiresAt:now.Add(sceneGrantTTL).Unix(),
	}
	token, err := signer.Sign(claims)
	if err != nil { t.Fatal(err) }
	if _, err := VerifySceneDownloadGrant(token+"x", publicKey, now); err == nil { t.Fatal("tampered signature accepted") }
	if _, err := VerifySceneDownloadGrant(token, publicKey, now.Add(sceneGrantTTL+time.Second)); err == nil { t.Fatal("expired grant accepted") }
	claims.Audience = "other-origin"
	wrongAudienceToken, err := signer.Sign(claims)
	if err != nil { t.Fatal(err) }
	if _, err := VerifySceneDownloadGrant(wrongAudienceToken, publicKey, now); err == nil { t.Fatal("wrong audience accepted") }
}


func TestVerifySceneDownloadGrantWithRegistryRequiresActiveGrant(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := NewSceneGrantSigner(privateKey)
	if err != nil { t.Fatal(err) }
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	claims := SceneDownloadGrantClaims{
		Issuer:sceneGrantIssuer, Audience:sceneGrantAudience, Subject:sceneTestUserID,
		WorldID:sceneTestWorldID, PackageID:grantTestPackageID, SceneID:"forest",
		Version:"1.0", ManifestSHA256:strings.Repeat("e", 64), Scope:sceneGrantScope,
		TokenID:"registered-token-id", IssuedAt:now.Unix(), ExpiresAt:now.Add(sceneGrantTTL).Unix(),
	}
	token, err := signer.Sign(claims)
	if err != nil { t.Fatal(err) }
	registry := grantTestStore{active:true}
	if _, err := VerifySceneDownloadGrantWithRegistry(context.Background(), token, publicKey, now, registry); err != nil {
		t.Fatalf("active registered grant rejected: %v", err)
	}
	registry.active = false
	if _, err := VerifySceneDownloadGrantWithRegistry(context.Background(), token, publicKey, now, registry); err == nil {
		t.Fatal("revoked/unregistered grant accepted")
	}
	if _, err := VerifySceneDownloadGrantWithRegistry(context.Background(), token, publicKey, now, nil); err == nil {
		t.Fatal("grant accepted without online registry")
	}
}


func TestSceneDownloadGrantDeploymentScopeIsSignedAndValidated(t *testing.T) {
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil { t.Fatal(err) }
	signer, err := NewSceneGrantSigner(privateKey)
	if err != nil { t.Fatal(err) }
	now := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)
	claims := SceneDownloadGrantClaims{
		Issuer: sceneGrantIssuer, Audience: sceneGrantAudience, Subject: sceneTestUserID,
		WorldID: sceneTestWorldID, PackageID: grantTestPackageID, SceneID: "forest",
		Version: "1.0.0", ManifestSHA256: strings.Repeat("c", 64), Scope: sceneGrantScope,
		TokenID: "deployment-grant-token-123456", DeploymentID: "423e4567-e89b-42d3-a456-426614174000",
		TargetWorldID: "523e4567-e89b-42d3-a456-426614174000",
		IssuedAt: now.Unix(), ExpiresAt: now.Add(sceneGrantTTL).Unix(),
	}
	token, err := signer.Sign(claims)
	if err != nil { t.Fatal(err) }
	verified, err := VerifySceneDownloadGrant(token, publicKey, now.Add(time.Second))
	if err != nil { t.Fatalf("deployment grant failed verification: %v", err) }
	if verified.DeploymentID != claims.DeploymentID || verified.TargetWorldID != claims.TargetWorldID {
		t.Fatalf("deployment scope was not retained in signed claims: %#v", verified)
	}
	claims.TargetWorldID = ""
	token, err = signer.Sign(claims)
	if err != nil { t.Fatal(err) }
	if _, err := VerifySceneDownloadGrant(token, publicKey, now.Add(time.Second)); err == nil {
		t.Fatal("grant with only one deployment scope identifier must be rejected")
	}
}
