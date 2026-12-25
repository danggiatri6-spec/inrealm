package terrain

import (
	"context"
	"errors"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const testWorldID = "123e4567-e89b-42d3-a456-426614174000"
const testUserID = "123e4567-e89b-42d3-a456-426614174001"

type fakeStore struct {
	getUserID string
	getWorldID string
	getX int32
	getY int32
	putUserID string
	putWorldID string
	putX int32
	putY int32
	putInput PutChunkInput
	getResult Chunk
	putResult Chunk
	getErr error
	putErr error
}

func (f *fakeStore) GetChunk(_ context.Context, userID, worldID string, x, y int32) (Chunk, error) {
	f.getUserID, f.getWorldID, f.getX, f.getY = userID, worldID, x, y
	return f.getResult, f.getErr
}

func (f *fakeStore) PutChunk(_ context.Context, userID, worldID string, x, y int32, input PutChunkInput) (Chunk, error) {
	f.putUserID, f.putWorldID, f.putX, f.putY, f.putInput = userID, worldID, x, y, input
	return f.putResult, f.putErr
}

type testResolver struct{}

func (testResolver) Resolve(*http.Request) (identity.Principal, error) {
	return identity.Principal{UserID: testUserID}, nil
}

func testHandler(store Store) http.Handler {
	mux := http.NewServeMux()
	Handler{Store: store}.Register(mux, identity.Authenticator{Resolver: testResolver{}})
	return mux
}

type fakeWaterBodyStore struct {
	*fakeStore
	listUserID, listWorldID, listLayerID, listAfterID string
	listLimit int
	listItems []WaterBody
	listNext string
	listErr error
	createErr error
}

func (f *fakeWaterBodyStore) ListWaterBodies(_ context.Context, userID, worldID, layerID, afterID string, limit int) ([]WaterBody, string, error) {
	f.listUserID, f.listWorldID, f.listLayerID, f.listAfterID, f.listLimit = userID, worldID, layerID, afterID, limit
	return f.listItems, f.listNext, f.listErr
}
func (f *fakeWaterBodyStore) CreateWaterBody(context.Context, string, string, string, CreateWaterBodyInput) (WaterBody, error) {
	return WaterBody{}, f.createErr
}
func (f *fakeWaterBodyStore) UpdateWaterBody(context.Context, string, string, string, string, UpdateWaterBodyInput) (WaterBody, error) {
	return WaterBody{}, errors.New("not implemented")
}
func (f *fakeWaterBodyStore) DeleteWaterBody(context.Context, string, string, string, string, uint64) error {
	return errors.New("not implemented")
}

func TestGetChunkUsesAuthenticatedPrincipalAndCoordinates(t *testing.T) {
	store := &fakeStore{
		getResult: Chunk{
			WorldID: testWorldID, ChunkX: -2, ChunkY: 3,
			SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
			Elevations: []float64{-10, -10, -5, -5}, Version: 7,
			UpdatedAt: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
		},
	}
	req := httptest.NewRequest(http.MethodGet,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/-2/3", nil)
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Cache-Control"); got != "private, no-store" {
		t.Fatalf("tenant terrain response cache policy = %q, want private, no-store", got)
	}
	if got := rec.Header().Get("Vary"); got != "Authorization" {
		t.Fatalf("tenant terrain response Vary = %q, want Authorization", got)
	}
	if store.getUserID != testUserID || store.getWorldID != testWorldID ||
		store.getX != -2 || store.getY != 3 {
		t.Fatalf("unexpected store args: %+v", store)
	}
}

func TestPutChunkPersistsValidatedInputForAuthenticatedUser(t *testing.T) {
	store := &fakeStore{
		putResult: Chunk{
			WorldID: testWorldID, ChunkX: 1, ChunkY: -1,
			SamplesPerSide: 2, ChunkWorldSize: 10, SampleSpacing: 10,
			Elevations: []float64{-4, -4, -8, -8}, Version: 2,
		},
	}
	body := `{"expected_version":0,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[-4,-4,-8,-8]}`
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/1/-1", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.putUserID != testUserID || store.putWorldID != testWorldID ||
		store.putX != 1 || store.putY != -1 {
		t.Fatalf("unexpected store args: %+v", store)
	}
	if store.putInput.Elevations[2] != -8 {
		t.Fatalf("negative terrain elevation was not preserved: %+v", store.putInput)
	}
}

func TestPutChunkRejectsMismatchedChunkSpan(t *testing.T) {
	store := &fakeStore{}
	body := `{"samples_per_side":3,"chunk_world_size":10,"sample_spacing":4,"elevations":[0,0,0,0,0,0,0,0,0]}`
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/0/0", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.putWorldID != "" {
		t.Fatal("invalid chunk must not reach storage")
	}
}

func TestPutChunkRejectsWrongElevationCount(t *testing.T) {
	store := &fakeStore{}
	body := `{"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[1,2,3]}`
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/0/0", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestPutChunkReturnsConflictForNewerLayerAwareDefaultLayer(t *testing.T) {
	store := &fakeStore{putErr: ErrLegacyLayerConflict}
	body := `{"expected_version":1,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[-4,-4,-8,-8]}`
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/1/-1", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "terrain_layer_conflict") {
		t.Fatalf("expected terrain_layer_conflict response, got %s", rec.Body.String())
	}
}

func TestPutChunkReturnsConflictForStaleVersion(t *testing.T) {
	store := &fakeStore{putErr: ErrVersionConflict}
	body := `{"expected_version":1,"samples_per_side":2,"chunk_world_size":10,"sample_spacing":10,"elevations":[-4,-4,-8,-8]}`
	req := httptest.NewRequest(http.MethodPut,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/1/-1", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)

	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestChunkHandlerRejectsInvalidWorldAndCoordinates(t *testing.T) {
	store := &fakeStore{}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/not-a-uuid/terrain/chunks/0/0", nil)
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}

	req = httptest.NewRequest(http.MethodGet,
		"/api/v1/worlds/"+testWorldID+"/terrain/chunks/999999999999/0", nil)
	rec = httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for out-of-range coordinate, got %d", rec.Code)
	}
}

func TestPutChunkRejectsVersionAbovePostgresBigint(t *testing.T) {
 input:=PutChunkInput{ExpectedVersion:uint64(1)<<63,SamplesPerSide:2,ChunkWorldSize:10,SampleSpacing:10,Elevations:[]float64{0,0,0,0}}
 if err:=validateChunkInput(input);err==nil{t.Fatal("expected_version above PostgreSQL BIGINT range must be rejected")}
}


func TestListWaterBodiesUsesCursorAndBoundedLimit(t *testing.T) {
	store := &fakeWaterBodyStore{fakeStore:&fakeStore{}, listNext:testUserID}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testUserID+"/water-bodies?after="+testUserID+"&limit=25", nil)
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK { t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String()) }
	if store.listUserID != testUserID || store.listWorldID != testWorldID || store.listLayerID != testUserID ||
		store.listAfterID != testUserID || store.listLimit != 25 {
		t.Fatalf("unexpected pagination arguments: %+v", store)
	}
	var response struct { Items []WaterBody `json:"items"`; NextCursor string `json:"next_cursor"` }
	if err := json.Unmarshal(rec.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	if response.NextCursor != testUserID { t.Fatalf("next_cursor=%q, want %q", response.NextCursor, testUserID) }
}

func TestListWaterBodiesRejectsInvalidPagination(t *testing.T) {
	for _, query := range []string{"?limit=0", "?limit=101", "?limit=abc", "?after=not-a-uuid"} {
		t.Run(query, func(t *testing.T) {
			store := &fakeWaterBodyStore{fakeStore:&fakeStore{}}
			req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testUserID+"/water-bodies"+query, nil)
			rec := httptest.NewRecorder()
			testHandler(store).ServeHTTP(rec, req)
			if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String()) }
			if store.listWorldID != "" { t.Fatal("invalid pagination request reached storage") }
		})
	}
}


func TestCreateWaterBodyReturnsConflictAtLayerQuota(t *testing.T) {
	store := &fakeWaterBodyStore{fakeStore: &fakeStore{}, createErr: ErrWaterBodyLimit}
	body := `{"water_type":"river","name":"Creek","geometry":{"type":"LineString","coordinates":[[0,0],[10,5]]}}`
	req := httptest.NewRequest(http.MethodPost,
		"/api/v1/worlds/"+testWorldID+"/terrain/layers/"+testUserID+"/water-bodies", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "water_body_limit_reached") {
		t.Fatalf("expected water_body_limit_reached response, got %s", rec.Body.String())
	}
}
