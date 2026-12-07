package world

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeStore struct { created CreateInput; owner string }
func (f *fakeStore) Create(_ context.Context, owner string, in CreateInput) (World, error) {
	f.created, f.owner = in, owner
	return World{ID:"123e4567-e89b-42d3-a456-426614174000", Slug:in.Slug, Name:in.Name, Type:in.Type, Visibility:in.Visibility, State:StateDraft, OwnerUserID:owner}, nil
}
func (f *fakeStore) Get(context.Context, string, string) (World, error) { return World{}, ErrNotFound }
func (f *fakeStore) List(context.Context, string) ([]World, error) { return []World{}, nil }
func (f *fakeStore) Update(context.Context, string, string, UpdateInput) (World, error) { return World{}, ErrNotFound }

func testHandler(store Store) http.Handler {
	mux := http.NewServeMux()
	Handler{Store:store}.Register(mux, identity.Authenticator{Resolver: testResolver{}})
	return mux
}
type testResolver struct{}
func (testResolver) Resolve(r *http.Request) (identity.Principal, error) {
	return identity.Principal{UserID:"123e4567-e89b-42d3-a456-426614174000"}, nil
}

func TestCreateWorldUsesAuthenticatedOwner(t *testing.T) {
	store := &fakeStore{}
	body := `{"slug":"quiet-garden","name":"Quiet Garden","type":"resident"}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds", strings.NewReader(body))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if store.owner != "123e4567-e89b-42d3-a456-426614174000" { t.Fatalf("owner was not taken from authenticated principal: %q", store.owner) }
}

func TestCreateWorldRejectsInvalidSlug(t *testing.T) {
	store := &fakeStore{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds", strings.NewReader(`{"slug":"Not Valid","name":"Bad","type":"resident"}`))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestCreateWorldRejectsUnknownFields(t *testing.T) {
	store := &fakeStore{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds", strings.NewReader(`{"slug":"ok","name":"OK","type":"resident","owner_user_id":"attacker"}`))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestGetWorldRejectsMalformedID(t *testing.T) {
	req := httptest.NewRequest(http.MethodGet, "/api/v1/worlds/not-a-uuid", nil)
	rec := httptest.NewRecorder()
	testHandler(&fakeStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestCreateWorldDefaultsToPrivateVisibility(t *testing.T) {
	store := &fakeStore{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds", strings.NewReader(`{"slug":"private-place","name":"Private Place","type":"resident"}`))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if store.created.Visibility != VisibilityPrivate { t.Fatalf("expected private default, got %q", store.created.Visibility) }
}

func TestCreateWorldRejectsPublicAsWorldType(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds", strings.NewReader(`{"slug":"public-place","name":"Public Place","type":"public"}`))
	rec := httptest.NewRecorder()
	testHandler(&fakeStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestCreateWorldAcceptsCommercialTypeAndPublicVisibility(t *testing.T) {
	store := &fakeStore{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds", strings.NewReader(`{"slug":"city-center","name":"City Center","type":"commercial","visibility":"public"}`))
	rec := httptest.NewRecorder()
	testHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if store.created.Type != TypeCommercial || store.created.Visibility != VisibilityPublic {
		t.Fatalf("unexpected type/visibility: %q/%q", store.created.Type, store.created.Visibility)
	}
}
