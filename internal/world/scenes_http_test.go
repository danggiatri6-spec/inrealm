package world

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const sceneTestUserID = "123e4567-e89b-42d3-a456-426614174000"
const sceneTestWorldID = "223e4567-e89b-42d3-a456-426614174000"

type sceneCatalogWorldStore struct { visible bool }
func (f sceneCatalogWorldStore) Create(context.Context, string, CreateInput) (World, error) { return World{}, nil }
func (f sceneCatalogWorldStore) Get(context.Context, string, string) (World, error) {
	if !f.visible { return World{}, ErrNotFound }
	return World{ID:sceneTestWorldID, State:StateActive}, nil
}
func (f sceneCatalogWorldStore) List(context.Context, string) ([]World, error) { return nil, nil }
func (f sceneCatalogWorldStore) Update(context.Context, string, string, UpdateInput) (World, error) { return World{}, nil }

type sceneCatalogPackageStore struct {
	published PublishScenePackageInput
	ownerID string
	listed []ScenePackage
	publishErr error
	statusWorldID string
	statusPackageID string
	status string
	statusErr error
	access ScenePackageAccess
	accessErr error
	grant SceneEntitlement
	grantErr error
	grantOwner string
	grantWorld string
	grantPackage string
	grantUser string
	grantExpiry *time.Time
	revokeErr error
	revokedUser string
	planOwner string
	planWorld string
	planCode string
	planPackageIDs []string
	planErr error
}
func (f *sceneCatalogPackageStore) SetWorldPlanScenePackages(_ context.Context, ownerID, worldID, planCode string, packageIDs []string) error {
	f.planOwner, f.planWorld, f.planCode = ownerID, worldID, planCode
	f.planPackageIDs = append([]string(nil), packageIDs...)
	return f.planErr
}
func (f *sceneCatalogPackageStore) GetScenePackageAccess(context.Context, string, string, string) (ScenePackageAccess, error) { return f.access, f.accessErr }
func (f *sceneCatalogPackageStore) GrantScenePackageAccess(_ context.Context, ownerID, worldID, packageID, userID string, expiresAt *time.Time) (SceneEntitlement, error) {
	f.grantOwner, f.grantWorld, f.grantPackage, f.grantUser, f.grantExpiry = ownerID, worldID, packageID, userID, expiresAt
	return f.grant, f.grantErr
}
func (f *sceneCatalogPackageStore) RevokeScenePackageAccess(_ context.Context, ownerID, worldID, packageID, userID string) error {
	f.ownerID, f.statusWorldID, f.statusPackageID, f.revokedUser = ownerID, worldID, packageID, userID
	return f.revokeErr
}
func (f *sceneCatalogPackageStore) ListScenePackages(context.Context, string) ([]ScenePackage, error) {
	return f.listed, nil
}
func (f *sceneCatalogPackageStore) SetScenePackageStatus(_ context.Context, ownerID, worldID, packageID, status string) error { f.ownerID, f.statusWorldID, f.statusPackageID, f.status = ownerID, worldID, packageID, status; return f.statusErr }
func (f *sceneCatalogPackageStore) PublishScenePackage(_ context.Context, ownerID, _ string, in PublishScenePackageInput) (ScenePackage, error) {
	f.ownerID, f.published = ownerID, in
	if f.publishErr != nil { return ScenePackage{}, f.publishErr }
	return ScenePackage{ID:"323e4567-e89b-42d3-a456-426614174000", WorldID:sceneTestWorldID,
		SceneID:in.SceneID, Version:in.Version, Name:in.Name, ManifestURL:in.ManifestURL,
		ManifestSHA256:in.ManifestSHA256}, nil
}

func sceneCatalogTestHandler(worlds Store, packages ScenePackageStore) http.Handler {
	mux := http.NewServeMux()
	ScenePackagesHandler{Worlds:worlds, Packages:packages}.Register(mux,
		identity.Authenticator{Resolver:testResolver{}})
	return mux
}

func TestListScenePackagesRequiresVisibleWorld(t *testing.T) {
	packages := &sceneCatalogPackageStore{listed: []ScenePackage{{SceneID:"forest", Version:"1.0.0", ManifestURL:"https://private-origin.example.test/manifest.json"}}}
	handler := sceneCatalogTestHandler(sceneCatalogWorldStore{visible:false}, packages)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+sceneTestWorldID+"/scenes", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound { t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String()) }
}

func TestListScenePackagesReturnsPublishedCatalog(t *testing.T) {
	packages := &sceneCatalogPackageStore{listed: []ScenePackage{{SceneID:"forest", Version:"1.0.0", ManifestURL:"https://private-origin.example.test/manifest.json"}}}
	handler := sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+sceneTestWorldID+"/scenes", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String()) }
	if !strings.Contains(rec.Body.String(), "\"scene_id\":\"forest\"") { t.Fatalf("catalog item missing: %s", rec.Body.String()) }
	if strings.Contains(rec.Body.String(), "manifest_url") || strings.Contains(rec.Body.String(), "private-origin.example.test") { t.Fatalf("catalog leaked private manifest origin: %s", rec.Body.String()) }
}

func TestPublishScenePackageUsesAuthenticatedPrincipal(t *testing.T) {
	packages := &sceneCatalogPackageStore{}
	body := `{"scene_id":"starter_forest","version":"1.0.0","name":"Starter Forest","manifest_url":"https://assets.example.test/scenes/forest/scene_manifest.json","manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes", strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if packages.ownerID != sceneTestUserID { t.Fatalf("publisher identity was not taken from auth context: %q", packages.ownerID) }
}

func TestPublishScenePackageRejectsUnknownFields(t *testing.T) {
	body := `{"scene_id":"forest","version":"1","name":"Forest","manifest_url":"https://assets.example.test/manifest.json","manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","published_by":"attacker"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes", strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, &sceneCatalogPackageStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestPublishScenePackageRejectsNonHTTPSAndInvalidDigest(t *testing.T) {
	base := PublishScenePackageInput{SceneID:"forest", Version:"1.0", Name:"Forest",
		ManifestURL:"https://assets.example.test/manifest.json",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	cases := []struct{name string; mutate func(*PublishScenePackageInput)}{
		{"http URL", func(in *PublishScenePackageInput){ in.ManifestURL = "http://assets.example.test/manifest.json" }},
		{"URL credentials", func(in *PublishScenePackageInput){ in.ManifestURL = "https://user:pass@assets.example.test/manifest.json" }},
		{"invalid hostname", func(in *PublishScenePackageInput){ in.ManifestURL = "https://.example.test/manifest.json" }},
		{"invalid port", func(in *PublishScenePackageInput){ in.ManifestURL = "https://assets.example.test:99999/manifest.json" }},
		{"backslash URL", func(in *PublishScenePackageInput){ in.ManifestURL = "https://assets.example.test\\\\@evil.test/manifest.json" }},
		{"digest", func(in *PublishScenePackageInput){ in.ManifestSHA256 = "not-a-digest" }},
		{"scene id", func(in *PublishScenePackageInput){ in.SceneID = "../escape" }},
		{"access policy", func(in *PublishScenePackageInput){ in.AccessPolicy = "publicly_paid" }},
	}
	for _, tc := range cases { t.Run(tc.name, func(t *testing.T) {
		in := base; tc.mutate(&in)
		if err := validateScenePackageInput(in); err == nil { t.Fatal("expected validation error") }
	}) }
}

func TestPublishScenePackageAcceptsSignedHTTPSURL(t *testing.T) {
	in := PublishScenePackageInput{SceneID:"forest", Version:"1.0", Name:"Forest",
		ManifestURL:"https://assets.example.test/manifest.json?token=short-lived",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if err := validateScenePackageInput(in); err != nil { t.Fatalf("valid signed HTTPS URL rejected: %v", err) }
}

func TestPublishScenePackageMapsOwnerAuthorizationFailure(t *testing.T) {
	packages := &sceneCatalogPackageStore{publishErr:ErrScenePackageForbidden}
	body := `{"scene_id":"forest","version":"1.0","name":"Forest","manifest_url":"https://assets.example.test/manifest.json","manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes", strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden { t.Fatalf("expected 403, got %d: %s", rec.Code, rec.Body.String()) }
	if !errors.Is(packages.publishErr, ErrScenePackageForbidden) { t.Fatal("test setup invalid") }
}

func TestSetScenePackageStatusUsesAuthenticatedOwner(t *testing.T) {
	packages := &sceneCatalogPackageStore{}
	packageID := "323e4567-e89b-42d3-a456-426614174000"
	body := `{"status":"disabled"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/"+packageID, strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent { t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String()) }
	if packages.ownerID != sceneTestUserID || packages.statusWorldID != sceneTestWorldID || packages.statusPackageID != packageID || packages.status != "disabled" {
		t.Fatalf("unexpected lifecycle arguments: %#v", packages)
	}
}

func TestSetScenePackageStatusRejectsInvalidStatusAndUnknownFields(t *testing.T) {
	for _, body := range []string{`{"status":"deleted"}`, `{"status":"disabled","owner_id":"attacker"}`} {
		req := httptest.NewRequest(http.MethodPatch, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000", strings.NewReader(body))
		rec := httptest.NewRecorder()
		sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, &sceneCatalogPackageStore{}).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400 for %s, got %d: %s", body, rec.Code, rec.Body.String()) }
	}
}

func TestSetScenePackageStatusMapsAuthorizationAndMissingPackage(t *testing.T) {
	for _, tc := range []struct{name string; err error; want int}{
		{"owner denied", ErrScenePackageForbidden, http.StatusForbidden},
		{"missing package", ErrNotFound, http.StatusNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packages := &sceneCatalogPackageStore{statusErr:tc.err}
			req := httptest.NewRequest(http.MethodPatch, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000", strings.NewReader(`{"status":"published"}`))
			rec := httptest.NewRecorder()
			sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
			if rec.Code != tc.want { t.Fatalf("expected %d, got %d: %s", tc.want, rec.Code, rec.Body.String()) }
		})
	}
}

func TestScenePackageAccessReturnsEntitlementDecision(t *testing.T) {
	packages := &sceneCatalogPackageStore{access:ScenePackageAccess{Allowed:false, Reason:"entitlement_required"}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000/access", nil)
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "entitlement_required") {
		t.Fatalf("expected entitlement decision, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestGrantScenePackageAccessUsesAuthenticatedOwnerAndValidatedTarget(t *testing.T) {
	packages := &sceneCatalogPackageStore{grant:SceneEntitlement{ID:"423e4567-e89b-42d3-a456-426614174000"}}
	body := `{"user_id":"523e4567-e89b-42d3-a456-426614174000","expires_at":"2030-01-01T00:00:00Z"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000/entitlements", strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if packages.grantOwner != sceneTestUserID || packages.grantUser != "523e4567-e89b-42d3-a456-426614174000" {
		t.Fatalf("grant identity was not derived correctly: %#v", packages)
	}
	if packages.grantExpiry == nil || !packages.grantExpiry.Equal(time.Date(2030,1,1,0,0,0,0,time.UTC)) {
		t.Fatalf("expiry not parsed: %#v", packages.grantExpiry)
	}
}

func TestGrantScenePackageAccessRejectsInvalidTargetAndUnknownFields(t *testing.T) {
	for _, body := range []string{
		`{"user_id":"not-a-uuid"}`,
		`{"user_id":"523e4567-e89b-42d3-a456-426614174000","role":"admin"}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000/entitlements", strings.NewReader(body))
		rec := httptest.NewRecorder()
		sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, &sceneCatalogPackageStore{}).ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400 for %s, got %d: %s", body, rec.Code, rec.Body.String()) }
	}
}

func TestRevokeScenePackageAccessUsesAuthenticatedOwner(t *testing.T) {
	packages := &sceneCatalogPackageStore{}
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000/entitlements/523e4567-e89b-42d3-a456-426614174000", nil)
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent { t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String()) }
	if packages.ownerID != sceneTestUserID || packages.revokedUser != "523e4567-e89b-42d3-a456-426614174000" {
		t.Fatalf("unexpected revoke arguments: %#v", packages)
	}
}

func TestGrantScenePackageAccessMapsValidationAndPersistenceErrors(t *testing.T) {
	for _, tc := range []struct{name string; err error; want int}{
		{"invalid expiry", ErrInvalidSceneEntitlement, http.StatusBadRequest},
		{"database failure", errors.New("database unavailable"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packages := &sceneCatalogPackageStore{grantErr:tc.err}
			body := `{"user_id":"523e4567-e89b-42d3-a456-426614174000"}`
			req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes/323e4567-e89b-42d3-a456-426614174000/entitlements", strings.NewReader(body))
			rec := httptest.NewRecorder()
			sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
			if rec.Code != tc.want { t.Fatalf("expected %d, got %d: %s", tc.want, rec.Code, rec.Body.String()) }
		})
	}
}

func TestSetWorldPlanScenePackagesUsesAuthenticatedOwner(t *testing.T) {
	packages := &sceneCatalogPackageStore{}
	body := `{"package_ids":["323e4567-e89b-42d3-a456-426614174000"]}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/worlds/"+sceneTestWorldID+"/plans/resident_plus/scene-packages", strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent { t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String()) }
	if packages.planOwner != sceneTestUserID || packages.planWorld != sceneTestWorldID ||
		packages.planCode != "resident_plus" || len(packages.planPackageIDs) != 1 {
		t.Fatalf("unexpected plan mapping arguments: %#v", packages)
	}
}

func TestSetWorldPlanScenePackagesMapsValidationAndPersistenceErrors(t *testing.T) {
	for _, tc := range []struct{name string; err error; want int}{
		{"invalid mapping", ErrInvalidSceneEntitlement, http.StatusBadRequest},
		{"database failure", errors.New("database unavailable"), http.StatusInternalServerError},
	} {
		t.Run(tc.name, func(t *testing.T) {
			packages := &sceneCatalogPackageStore{planErr:tc.err}
			body := `{"package_ids":[]}`
			req := httptest.NewRequest(http.MethodPut, "/api/v1/worlds/"+sceneTestWorldID+"/plans/resident_plus/scene-packages", strings.NewReader(body))
			rec := httptest.NewRecorder()
			sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
			if rec.Code != tc.want { t.Fatalf("expected %d, got %d: %s", tc.want, rec.Code, rec.Body.String()) }
		})
	}
}

func TestSetWorldPlanScenePackagesRequiresPackageIDsField(t *testing.T) {
	packages := &sceneCatalogPackageStore{}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/worlds/"+sceneTestWorldID+"/plans/resident_plus/scene-packages", strings.NewReader(`{}`))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when package_ids is omitted, got %d: %s", rec.Code, rec.Body.String())
	}
}


func TestPublishScenePackageSupportsPreStagedPrivatePackage(t *testing.T) {
	packageID := "323e4567-e89b-42d3-a456-426614174000"
	body := `{"package_id":"`+packageID+`","scene_id":"starter_forest","version":"1.0.0","name":"Starter Forest","manifest_sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`
	packages := &sceneCatalogPackageStore{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+sceneTestWorldID+"/scenes", strings.NewReader(body))
	rec := httptest.NewRecorder()
	sceneCatalogTestHandler(sceneCatalogWorldStore{visible:true}, packages).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if packages.published.PackageID != packageID || packages.published.ManifestURL != "" {
		t.Fatalf("private package metadata not preserved: %#v", packages.published)
	}
}

func TestPublishScenePackageRejectsInvalidExplicitPackageID(t *testing.T) {
	in := PublishScenePackageInput{PackageID:"../../escape", SceneID:"forest", Version:"1.0", Name:"Forest",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if err := validateScenePackageInput(in); err == nil { t.Fatal("invalid explicit package ID unexpectedly accepted") }
}

func TestPublishScenePackageAllowsLegacyURLOmissionOnlyForPrivateOrigin(t *testing.T) {
	in := PublishScenePackageInput{PackageID:"323e4567-e89b-42d3-a456-426614174000", SceneID:"forest", Version:"1.0", Name:"Forest",
		ManifestSHA256:"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}
	if err := validateScenePackageInput(in); err != nil { t.Fatalf("private-origin metadata rejected: %v", err) }
}
