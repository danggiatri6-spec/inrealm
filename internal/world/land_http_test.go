package world

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeLandRegionStore struct {
	worldID string
	regionX int32
	regionY int32
	result LandRegionSnapshot
	err error
}

func (f *fakeLandRegionStore) GetLandRegion(_ context.Context, _ string, worldID string, regionX, regionY int32) (LandRegionSnapshot, error) {
	f.worldID, f.regionX, f.regionY = worldID, regionX, regionY
	return f.result, f.err
}

func landTestHandler(store LandRegionStore) http.Handler {
	mux := http.NewServeMux()
	LandHandler{Store: store}.Register(mux, identity.Authenticator{Resolver: testResolver{}})
	return mux
}

func TestGetLandRegionParsesSignedCoordinates(t *testing.T) {
	store := &fakeLandRegionStore{result: LandRegionSnapshot{Revision: 1}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/land/regions/-2/7", nil)
	rec := httptest.NewRecorder()
	landTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String()) }
	if store.regionX != -2 || store.regionY != 7 { t.Fatalf("unexpected coordinates: %d,%d", store.regionX, store.regionY) }
}

func TestGetLandRegionRejectsInvalidCoordinates(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/land/regions/not-an-int/0", nil)
	rec := httptest.NewRecorder()
	landTestHandler(&fakeLandRegionStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestGetLandRegionRejectsInvalidWorldID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/not-a-uuid/land/regions/0/0", nil)
	rec := httptest.NewRecorder()
	landTestHandler(&fakeLandRegionStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestGetLandRegionHidesPrivateWorldFromNonMembers(t *testing.T) {
	store := &fakeLandRegionStore{err: ErrNotFound}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/land/regions/0/0", strings.NewReader(""))
	rec := httptest.NewRecorder()
	landTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound { t.Fatalf("expected 404, got %d", rec.Code) }
}
