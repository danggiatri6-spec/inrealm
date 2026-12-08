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
	mutationResult LandMutationResult
	mutationErr error
	err error
}

func (f *fakeLandRegionStore) GetLandRegion(_ context.Context, _ string, worldID string, regionX, regionY int32) (LandRegionSnapshot, error) {
	f.worldID, f.regionX, f.regionY = worldID, regionX, regionY
	return f.result, f.err
}

func (f *fakeLandRegionStore) CreateLandParcel(_ context.Context, _ string, worldID string, regionX, regionY int32, _ CreateLandParcelInput) (LandMutationResult, error) {
	f.worldID, f.regionX, f.regionY = worldID, regionX, regionY
	return f.mutationResult, f.mutationErr
}

func (f *fakeLandRegionStore) AllocateLandCells(_ context.Context, _ string, worldID string, regionX, regionY int32, _ AllocateLandCellsInput) (LandMutationResult, error) {
	f.worldID, f.regionX, f.regionY = worldID, regionX, regionY
	return f.mutationResult, f.mutationErr
}

func landTestHandler(store LandMutationStore) http.Handler {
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

 
func TestValidateLandMutationCellsRejectsInvalidInput(t *testing.T) {
	cases := []struct {
		name string
		revision int64
		cells []LandCellCoordinate
	}{
		{"missing revision", 0, []LandCellCoordinate{{CellX:1, CellY:1}}},
		{"empty cells", 1, nil},
		{"out of range", 1, []LandCellCoordinate{{CellX:64, CellY:1}}},
		{"duplicate cells", 1, []LandCellCoordinate{{CellX:1, CellY:1},{CellX:1, CellY:1}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := validateLandMutationCells(tc.revision, tc.cells); err == nil {
				t.Fatal("expected invalid land mutation")
			}
		})
	}
}

 
func TestCreateLandParcelRoute(t *testing.T) {
	store := &fakeLandRegionStore{mutationResult: LandMutationResult{Revision:2,ParcelID:"223e4567-e89b-42d3-a456-426614174000"}}
	body := `{"expected_revision":1,"name":"Garden","description":"Courtyard","cells":[{"cell_x":1,"cell_y":2}]}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/land/regions/-1/3/parcels", strings.NewReader(body))
	rec := httptest.NewRecorder()
	landTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if store.regionX != -1 || store.regionY != 3 { t.Fatalf("unexpected coordinates: %d,%d", store.regionX, store.regionY) }
}

func TestAllocateLandCellsMapsStaleRevisionToConflict(t *testing.T) {
	store := &fakeLandRegionStore{mutationErr: ErrLandRevisionConflict}
	body := `{"expected_revision":2,"parcel_id":"223e4567-e89b-42d3-a456-426614174000","cells":[{"cell_x":1,"cell_y":2}]}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/land/regions/0/0/allocation", strings.NewReader(body))
	rec := httptest.NewRecorder()
	landTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict { t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String()) }
}
