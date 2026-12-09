package world

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeSceneDeploymentStore struct {
	ownerID string
	deletedID string
	created CreateSceneDeploymentInput
	items []SceneDeployment
	item SceneDeployment
	err error
}

func (f *fakeSceneDeploymentStore) CreateSceneDeployment(_ context.Context, ownerID string, in CreateSceneDeploymentInput) (SceneDeployment, error) {
	f.ownerID, f.created = ownerID, in
	return f.item, f.err
}
func (f *fakeSceneDeploymentStore) ListMySceneDeployments(_ context.Context, userID string) ([]SceneDeployment, error) {
	f.ownerID = userID
	return f.items, f.err
}
func (f *fakeSceneDeploymentStore) UpdateSceneDeployment(_ context.Context, ownerID, id string, in UpdateSceneDeploymentInput) (SceneDeployment, error) {
	f.ownerID = ownerID
	return f.item, f.err
}
func (f *fakeSceneDeploymentStore) DeleteSceneDeployment(_ context.Context, userID, id string) error {
	f.ownerID, f.deletedID = userID, id
	return f.err
}
func (f *fakeSceneDeploymentStore) ResolveSceneDeployment(_ context.Context, userID string, position SceneDeploymentPosition) (SceneDeployment, error) {
	f.ownerID = userID
	return f.item, f.err
}

func TestSceneDeploymentCreateUsesAuthenticatedOwner(t *testing.T) {
	store := &fakeSceneDeploymentStore{item: SceneDeployment{ID: "deployment-1"}}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: testResolver{}}
	SceneDeploymentsHandler{Store: store}.Register(mux, auth)
	body := `{"target_world_id":"123e4567-e89b-42d3-a456-426614174201","source_package_id":"123e4567-e89b-42d3-a456-426614174202","name":"My Scene","skybox_id":"123e4567-e89b-42d3-a456-426614174203","grid_id":"agni","region_id":"123e4567-e89b-42d3-a456-426614174204","region_handle":1099511627776,"min_x":10,"min_y":20,"min_z":30,"max_x":20,"max_y":30,"max_z":40}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/me/scene-deployments", strings.NewReader(body))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusCreated { t.Fatalf("status=%d body=%s", response.Code, response.Body.String()) }
	if store.ownerID != sceneTestUserID { t.Fatalf("deployment owner must come from auth principal, got %q", store.ownerID) }
	if store.created.Name != "My Scene" { t.Fatalf("request was not forwarded: %+v", store.created) }
}

func TestSceneDeploymentCreateRejectsInvalidBounds(t *testing.T) {
	store := &fakeSceneDeploymentStore{}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: testResolver{}}
	SceneDeploymentsHandler{Store: store}.Register(mux, auth)
	body := `{"target_world_id":"123e4567-e89b-42d3-a456-426614174201","source_package_id":"123e4567-e89b-42d3-a456-426614174202","name":"My Scene","skybox_id":"123e4567-e89b-42d3-a456-426614174203","grid_id":"agni","region_id":"123e4567-e89b-42d3-a456-426614174204","region_handle":1099511627776,"min_x":20,"min_y":20,"min_z":30,"max_x":10,"max_y":30,"max_z":40}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/me/scene-deployments", strings.NewReader(body))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusBadRequest { t.Fatalf("status=%d body=%s", response.Code, response.Body.String()) }
	if store.ownerID != "" { t.Fatal("invalid deployment must not reach the store") }
}

func TestMySceneDeploymentsListsAuthenticatedUser(t *testing.T) {
	store := &fakeSceneDeploymentStore{items: []SceneDeployment{{ID: "deployment-1"}}}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: testResolver{}}
	SceneDeploymentsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/me/scene-deployments", nil)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusOK { t.Fatalf("status=%d body=%s", response.Code, response.Body.String()) }
	if store.ownerID != sceneTestUserID { t.Fatalf("list must use authenticated principal, got %q", store.ownerID) }
}


func TestSceneDeploymentUpdateUsesAuthenticatedOwner(t *testing.T) {
	store := &fakeSceneDeploymentStore{item: SceneDeployment{ID: "deployment-1", Revision: 2}}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: testResolver{}}
	SceneDeploymentsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodPatch, "/api/v1/me/scene-deployments/123e4567-e89b-42d3-a456-426614174205", strings.NewReader(`{"expected_revision":1,"name":"Updated"}`))
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusOK { t.Fatalf("status=%d body=%s", response.Code, response.Body.String()) }
	if store.ownerID != sceneTestUserID { t.Fatalf("update must use authenticated principal, got %q", store.ownerID) }
}

func TestSceneDeploymentDeleteUsesAuthenticatedOwner(t *testing.T) {
	store := &fakeSceneDeploymentStore{}
	mux := http.NewServeMux()
	auth := identity.Authenticator{Resolver: testResolver{}}
	SceneDeploymentsHandler{Store: store}.Register(mux, auth)
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/me/scene-deployments/123e4567-e89b-42d3-a456-426614174205", nil)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, req)
	if response.Code != http.StatusNoContent { t.Fatalf("status=%d body=%s", response.Code, response.Body.String()) }
	if store.ownerID != sceneTestUserID || store.deletedID == "" { t.Fatalf("delete must use authenticated principal: %+v", store) }
}
