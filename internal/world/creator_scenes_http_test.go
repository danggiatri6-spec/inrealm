package world

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

const creatorSceneTestProjectID = "323e4567-e89b-42d3-a456-426614174000"

type fakeCreatorSceneProjectStore struct {
	created CreateCreatorSceneInput
	saved SaveCreatorSceneInput
	saveAs SaveAsCreatorSceneInput
	ownerID string
	projectID string
	listed []CreatorSceneProject
	detail CreatorSceneProjectDetail
	err error
}

func (f *fakeCreatorSceneProjectStore) ListCreatorSceneProjects(_ context.Context, ownerID string) ([]CreatorSceneProject, error) {
	f.ownerID = ownerID
	return f.listed, f.err
}
func (f *fakeCreatorSceneProjectStore) GetCreatorSceneProject(_ context.Context, ownerID, projectID string) (CreatorSceneProjectDetail, error) {
	f.ownerID, f.projectID = ownerID, projectID
	return f.detail, f.err
}
func (f *fakeCreatorSceneProjectStore) CreateCreatorSceneProject(_ context.Context, ownerID string, in CreateCreatorSceneInput) (CreatorSceneProjectDetail, error) {
	f.ownerID, f.created = ownerID, in
	return f.detail, f.err
}
func (f *fakeCreatorSceneProjectStore) SaveCreatorSceneProject(_ context.Context, ownerID, projectID string, in SaveCreatorSceneInput) (CreatorSceneProjectDetail, error) {
	f.ownerID, f.projectID, f.saved = ownerID, projectID, in
	return f.detail, f.err
}
func (f *fakeCreatorSceneProjectStore) SaveAsCreatorSceneProject(_ context.Context, ownerID, projectID string, in SaveAsCreatorSceneInput) (CreatorSceneProjectDetail, error) {
	f.ownerID, f.projectID, f.saveAs = ownerID, projectID, in
	return f.detail, f.err
}

func creatorSceneTestHandler(store CreatorSceneProjectStore) http.Handler {
	mux := http.NewServeMux()
	CreatorSceneProjectsHandler{Store: store}.Register(mux, identity.Authenticator{Resolver: testResolver{}})
	return mux
}

func TestCreatorSceneCreateUsesAuthenticatedOwnerAndVersionedDocument(t *testing.T) {
	store := &fakeCreatorSceneProjectStore{}
	body := `{"name":"Beach House","description":"Draft","document":{"schema_version":"1.0","nodes":[]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/creator/scenes", strings.NewReader(body))
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.ownerID != sceneTestUserID {
		t.Fatalf("owner must come from authenticated principal, got %q", store.ownerID)
	}
	if string(store.created.Document) != `{"schema_version":"1.0","nodes":[]}` {
		t.Fatalf("unexpected source document: %s", store.created.Document)
	}
}

func TestCreatorSceneRejectsDocumentWithoutSchemaVersion(t *testing.T) {
	body := `{"name":"Bad","document":{"nodes":[]}}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/creator/scenes", strings.NewReader(body))
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(&fakeCreatorSceneProjectStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCreatorSceneSaveUsesExpectedRevision(t *testing.T) {
	store := &fakeCreatorSceneProjectStore{}
	body := `{"expected_revision":4,"document":{"schema_version":"1.0","nodes":[{"id":"chair"}]}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/creator/scenes/"+creatorSceneTestProjectID, strings.NewReader(body))
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.saved.ExpectedRevision != 4 || store.projectID != creatorSceneTestProjectID {
		t.Fatalf("save did not preserve project/revision: %+v %q", store.saved, store.projectID)
	}
}

func TestCreatorSceneSaveMapsStaleRevisionToConflict(t *testing.T) {
	store := &fakeCreatorSceneProjectStore{err: ErrCreatorSceneConflict}
	body := `{"expected_revision":1,"document":{"schema_version":"1.0","nodes":[]}}`
	req := httptest.NewRequest(http.MethodPut, "/api/v1/creator/scenes/"+creatorSceneTestProjectID, strings.NewReader(body))
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCreatorSceneSaveAsCreatesIndependentProjectFromSelectedRevision(t *testing.T) {
	store := &fakeCreatorSceneProjectStore{}
	body := `{"name":"Beach House Night","description":"Night variant","source_revision":3}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/creator/scenes/"+creatorSceneTestProjectID+"/save-as", strings.NewReader(body))
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String())
	}
	if store.saveAs.SourceRevision != 3 || store.saveAs.Name != "Beach House Night" {
		t.Fatalf("unexpected Save As input: %+v", store.saveAs)
	}
	if store.ownerID != sceneTestUserID {
		t.Fatalf("Save As owner must come from authenticated principal, got %q", store.ownerID)
	}
}

func TestCreatorSceneSaveAsMapsMissingSourceRevision(t *testing.T) {
	store := &fakeCreatorSceneProjectStore{err: ErrCreatorSceneConflict}
	body := `{"name":"Variant","source_revision":99}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/creator/scenes/"+creatorSceneTestProjectID+"/save-as", strings.NewReader(body))
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusConflict {
		t.Fatalf("expected 409, got %d: %s", rec.Code, rec.Body.String())
	}
}

func TestCreatorSceneGetHidesProjectsOwnedByOtherUsers(t *testing.T) {
	store := &fakeCreatorSceneProjectStore{err: ErrCreatorSceneNotFound}
	req := httptest.NewRequest(http.MethodGet, "/api/v1/creator/scenes/"+creatorSceneTestProjectID, nil)
	rec := httptest.NewRecorder()
	creatorSceneTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d: %s", rec.Code, rec.Body.String())
	}
	if !errors.Is(store.err, ErrCreatorSceneNotFound) {
		t.Fatal("test store did not simulate private project")
	}
}

func TestValidateCreatorSceneDocumentRequiresObjectAndSchemaVersion(t *testing.T) {
	cases := []string{"", "[]", "null", `{"schema_version":""}`, `{"schema_version":12}`, `{"schema_version":" 1.0 "}`}
	for _, document := range cases {
		if _, err := validateCreatorSceneDocument([]byte(document)); err == nil {
			t.Fatalf("expected validation error for %q", document)
		}
	}
	if _, err := validateCreatorSceneDocument([]byte(`{"schema_version":"1.0","nodes":[]}`)); err != nil {
		t.Fatalf("valid source document rejected: %v", err)
	}
}
