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
	layerChunk LayerChunk
	putLayerChunkInput PutLayerChunkInput
	putLayerChunkUserID string
	putLayerChunkErr error
	updateLayerInput UpdateLayerInput
	updateLayerUserID string
	updateLayerResult Layer
	updateLayerErr error
	deleteLayerUserID string
	deleteLayerID string
	deleteLayerVersion uint64
	deleteLayerErr error
	listErr error
	createErr error
	getWaterErr error
	putWaterErr error
	manifest TerrainManifest
	manifestUserID string
	manifestErr error
	batchChunks []LayerChunk
	batchUserID string
	batchBounds [4]int32
	batchErr error
}

func (f *fakeLayerStore) GetTerrainManifest(_ context.Context, userID, worldID string) (TerrainManifest, error) {
	f.manifestUserID = userID
	return f.manifest, f.manifestErr
}
func (f *fakeLayerStore) GetLayerChunks(_ context.Context, userID, worldID, layerID string, minX, maxX, minY, maxY int32) ([]LayerChunk, error) {
	f.batchUserID = userID
	f.batchBounds = [4]int32{minX, maxX, minY, maxY}
	return f.batchChunks, f.batchErr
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
func (f *fakeLayerStore) GetLayerChunk(_ context.Context, userID, worldID, layerID string, chunkX, chunkY int32) (LayerChunk, error) {
	f.putLayerChunkUserID = userID
	return f.layerChunk, nil
}
func (f *fakeLayerStore) PutLayerChunk(_ context.Context, userID, worldID, layerID string, chunkX, chunkY int32, input PutLayerChunkInput) (LayerChunk, error) {
	f.putLayerChunkUserID, f.putLayerChunkInput = userID, input
	return f.layerChunk, f.putLayerChunkErr
}
func (f *fakeLayerStore) DeleteLayer(_ context.Context,userID,worldID,layerID string,expectedVersion uint64) error {
	f.deleteLayerUserID, f.deleteLayerID, f.deleteLayerVersion = userID, layerID, expectedVersion
	return f.deleteLayerErr
}

func (f *fakeLayerStore) UpdateLayer(_ context.Context,userID,worldID,layerID string,input UpdateLayerInput)(Layer,error){
	f.updateLayerUserID,f.updateLayerInput=userID,input
	return f.updateLayerResult,f.updateLayerErr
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

func TestPutLayerChunkValidatesShapeAndRoutesAuthenticatedUser(t *testing.T) {
	store := &fakeLayerStore{fakeStore:&fakeStore{}, layerChunk:LayerChunk{WorldID:testWorldID,LayerID:testWorldID,ChunkX:-2,ChunkY:4,SamplesPerSide:2,ChunkWorldSize:10,SampleSpacing:10,HeightOffsets:[]float64{-30,-30,20,20},Version:2}}
	body := `{"expected_version":1,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"height_offsets":[-30,-30,20,20]}`
	req := httptest.NewRequest(http.MethodPut,"/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID+"/chunks/-2/4",strings.NewReader(body))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec,req)
	if rec.Code!=http.StatusOK { t.Fatalf("expected 200, got %d: %s",rec.Code,rec.Body.String()) }
	if store.putLayerChunkUserID!=testUserID || store.putLayerChunkInput.ExpectedVersion!=1 || len(store.putLayerChunkInput.HeightOffsets)!=4 {
		t.Fatalf("unexpected layer chunk arguments: %+v",store)
	}
}

func TestPutLayerChunkRejectsWrongSampleCount(t *testing.T) {
	store := &fakeLayerStore{fakeStore:&fakeStore{}}
	body := `{"expected_version":0,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"height_offsets":[0,1,2]}`
	req := httptest.NewRequest(http.MethodPut,"/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID+"/chunks/0/0",strings.NewReader(body))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec,req)
	if rec.Code!=http.StatusBadRequest { t.Fatalf("expected 400, got %d: %s",rec.Code,rec.Body.String()) }
	if store.putLayerChunkUserID!="" { t.Fatal("invalid layer chunk reached persistence") }
}

func TestUpdateTerrainLayerUsesOptimisticVersion(t *testing.T) {
	store:=&fakeLayerStore{fakeStore:&fakeStore{},updateLayerResult:Layer{ID:testWorldID,WorldID:testWorldID,Name:"Upper",ReferenceElevationM:210,MinHeightOffsetM:-40,MaxHeightOffsetM:90,Version:2}}
	body:=`{"expected_version":1,"name":"Upper","reference_elevation_m":210,"min_height_offset_m":-40,"max_height_offset_m":90}`
	req:=httptest.NewRequest(http.MethodPatch,"/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID,strings.NewReader(body))
	rec:=httptest.NewRecorder();layerTestHandler(store).ServeHTTP(rec,req)
	if rec.Code!=http.StatusOK{t.Fatalf("expected 200, got %d: %s",rec.Code,rec.Body.String())}
	if store.updateLayerUserID!=testUserID||store.updateLayerInput.ExpectedVersion!=1||store.updateLayerInput.ReferenceElevationM!=210{
		t.Fatalf("unexpected layer update arguments: %+v",store)
	}
}

func TestUpdateTerrainLayerReturnsConflictWhenRangeWouldExcludeSamples(t *testing.T) {
	store:=&fakeLayerStore{fakeStore:&fakeStore{},updateLayerErr:ErrLayerRangeConflict}
	body:=`{"expected_version":1,"name":"Upper","reference_elevation_m":210,"min_height_offset_m":-40,"max_height_offset_m":15}`
	req:=httptest.NewRequest(http.MethodPatch,"/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID,strings.NewReader(body))
	rec:=httptest.NewRecorder();layerTestHandler(store).ServeHTTP(rec,req)
	if rec.Code!=http.StatusConflict{t.Fatalf("expected 409, got %d: %s",rec.Code,rec.Body.String())}
}

func TestGetTerrainManifestUsesAuthenticatedUserAndNoStore(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}, manifest: TerrainManifest{
		WorldID: testWorldID,
		Layers: []TerrainLayerManifest{{
			Layer: Layer{ID: testWorldID, WorldID: testWorldID, Name: "Ground", Version: 4},
			WaterConfig: WaterConfig{WorldID: testWorldID, LayerID: testWorldID, SurfaceElevationM: 200, WaterConfigVersion: 3},
			Chunks: []TerrainChunkManifest{{ChunkX: -1, ChunkY: 2, Version: 9}},
			WaterBodies: []TerrainWaterBodyManifest{{ID: testWorldID, Type: WaterLake, Name: "Lake", Version: 5}},
		}},
	}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+testWorldID+"/terrain/manifest", nil)
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String()) }
	if store.manifestUserID != testUserID { t.Fatalf("manifest used principal %q", store.manifestUserID) }
	if rec.Header().Get("Cache-Control") != "private, no-store" { t.Fatal("manifest must not be shared-cacheable") }
	if !strings.Contains(rec.Body.String(), "\"water_config_version\":3") ||
		!strings.Contains(rec.Body.String(), "\"chunk_x\":-1") ||
		!strings.Contains(rec.Body.String(), "\"water_type\":\"lake\"") {
		t.Fatalf("manifest response omitted version metadata: %s", rec.Body.String())
	}
}

func TestGetTerrainManifestRejectsOversizedSnapshot(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}, manifestErr: ErrTerrainManifestTooLarge}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+testWorldID+"/terrain/manifest", nil)
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusRequestEntityTooLarge { t.Fatalf("expected 413, got %d: %s", rec.Code, rec.Body.String()) }
}

func TestGetLayerChunksUsesBoundedBatchAndAuthenticatedUser(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}, batchChunks: []LayerChunk{{
		WorldID: testWorldID, LayerID: testWorldID, ChunkX: -1, ChunkY: 2,
		SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
		HeightOffsets: []float64{0, 1, 2, 3}, Version: 7,
	}}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID+"/chunks?min_x=-2&max_x=1&min_y=0&max_y=3", nil)
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String()) }
	if store.batchUserID != testUserID || store.batchBounds != [4]int32{-2, 1, 0, 3} {
		t.Fatalf("unexpected batch read arguments: user=%q bounds=%v", store.batchUserID, store.batchBounds)
	}
	if !strings.Contains(rec.Body.String(), "\"version\":7") { t.Fatalf("batch response omitted chunk version: %s", rec.Body.String()) }
}

func TestGetLayerChunksRejectsOversizedRegionBeforeStorage(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID+"/chunks?min_x=0&max_x=8&min_y=0&max_y=1", nil)
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String()) }
	if store.batchUserID != "" { t.Fatal("oversized region reached storage") }
}

func TestValidateLayerChunkBatchBounds(t *testing.T) {
	if err := ValidateLayerChunkBatchBounds(-4, 3, -4, 3); err != nil { t.Fatalf("8x8 batch rejected: %v", err) }
	if err := ValidateLayerChunkBatchBounds(0, 8, 0, 1); err == nil { t.Fatal("9x2 batch must be rejected") }
	if err := ValidateLayerChunkBatchBounds(2, 1, 0, 0); err == nil { t.Fatal("reversed bounds must be rejected") }
}


func TestDeleteTerrainLayerUsesAuthenticatedUserAndExpectedVersion(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}}
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID,
		strings.NewReader(`{"expected_version":4}`))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent { t.Fatalf("expected 204, got %d: %s", rec.Code, rec.Body.String()) }
	if store.deleteLayerUserID != testUserID || store.deleteLayerID != testWorldID || store.deleteLayerVersion != 4 {
		t.Fatalf("unexpected delete arguments: %+v", store)
	}
	if rec.Header().Get("Cache-Control") != "private, no-store" { t.Fatal("delete response must not be shared-cacheable") }
}

func TestDeleteTerrainLayerProtectsDefaultLayer(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}, deleteLayerErr: ErrDefaultLayerCannotDelete}
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID,
		strings.NewReader(`{"expected_version":1}`))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict { t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String()) }
}

func TestDeleteTerrainLayerRequiresExpectedVersion(t *testing.T) {
	store := &fakeLayerStore{fakeStore: &fakeStore{}}
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testWorldID,
		strings.NewReader(`{"expected_version":0}`))
	rec := httptest.NewRecorder()
	layerTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String()) }
	if store.deleteLayerUserID != "" { t.Fatal("invalid delete request reached storage") }
}
