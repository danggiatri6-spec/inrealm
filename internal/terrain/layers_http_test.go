package terrain

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeLayerStore struct {
	*fakeStore
	layers []Layer
	createdLayer Layer
	water WaterConfig
	createInput CreateLayerInput
	createUserID string
	waterUserID string
	waterExpectedVersion uint64
	waterSurface float64
	listErr error
	createErr error
	getWaterErr error
	putWaterErr error
}

func (f *fakeLayerStore) ListLayers(_ context.Context, userID, worldID string) ([]Layer, error) {
	f.createUserID = userID
	return f.layers, f.listErr
}
func (f *fakeLayerStore) CreateLayer(_ context.Context, userID, worldID string, input CreateLayerInput) (Layer, error) {
	f.createUserID, f.createInput = userID, input
	return f.createdLayer, f.createErr
}
func (f *fakeLayerStore) GetWaterConfig(_ context.Context, userID, worldID, layerID string) (WaterConfig, error) {
	f.waterUserID = userID
	return f.water, f.getWaterErr
}
func (f *fakeLayerStore) PutWaterConfig(_ context.Context, userID, worldID, layerID string, expectedVersion uint64, surface float64) (WaterConfig, error) {
	f.waterUserID, f.waterExpectedVersion, f.waterSurface = userID, expectedVersion, surface
	return f.water, f.putWaterErr
}

func layerTestHandler(store *fakeLayerStore) http.Handler {
	mux := http.NewServeMux()
	Handler{Store: store}.Register(mux, identity.Authenticator{Resolver: testResolver{}})
	return mux
}

func TestCreateTerrainLayerUsesAuthenticatedUser(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}, createdLayer: Layer{ID: testWorldID, WorldID: testWorldID, Name: "Upper", ReferenceElevationM: 200, MinHeightOffsetM: -30, MaxHeightOffsetM: 80, Version: 1}}
	body := `{"name":"Upper","reference_elevation_m":200,"min_height_offset_m":-30,"max_height_offset_m":80}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+testWorldID+"/terrain/layers", strings.NewReader(body))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if store.createUserID != testUserID || store.createInput.ReferenceElevationM != 200 ||
		store.createInput.MinHeightOffsetM != -30 || store.createInput.MaxHeightOffsetM != 80 {
		t.Fatalf("unexpected create-layer input or principal: %+v", store)
	}
}

func TestCreateTerrainLayerRejectsInvalidElevationRange(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}}
	body := `{"name":"Broken","reference_elevation_m":200,"min_height_offset_m":80,"max_height_offset_m":-30}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/"+testWorldID+"/terrain/layers", strings.NewReader(body))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String()) }
	if store.createUserID != "" { t.Fatal("invalid layer reached persistence") }
}

func TestPutWaterConfigUsesExpectedVersion(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}, water: WaterConfig{WorldID:testWorldID, LayerID:testWorldID, SurfaceElevationM: 12, WaterConfigVersion: 3}}
	body := `{"expected_version":2,"surface_elevation_m":12}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID+"/water", strings.NewReader(body))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String()) }
	if store.waterUserID != testUserID || store.waterExpectedVersion != 2 || store.waterSurface != 12 {
		t.Fatalf("unexpected water update arguments: %+v", store)
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" { t.Fatal("water response must not be shared-cacheable") }
}

func TestPutWaterConfigRejectsNonFiniteJSONNumber(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}}
	body := `{"expected_version":0,"surface_elevation_m":1e999}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID+"/water", strings.NewReader(body))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String()) }
	if store.waterUserID != "" { t.Fatal("invalid water surface reached persistence") }
}
