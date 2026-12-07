package world

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeMemberStore struct { addedUser, addedRole, actor string; removedUser string }
func (f *fakeMemberStore) ListMembers(context.Context, string, string) ([]Member, error) {
	return []Member{{UserID:"123e4567-e89b-42d3-a456-426614174001", Role:"resident", JoinedAt:time.Unix(1,0)}}, nil
}
func (f *fakeMemberStore) AddMember(_ context.Context, actor, _, user, role string) (Member, error) {
	f.actor, f.addedUser, f.addedRole = actor, user, role
	return Member{UserID:user, Role:role, JoinedAt:time.Unix(1,0)}, nil
}
func (f *fakeMemberStore) RemoveMember(_ context.Context, actor, _, user string) error {
	f.actor, f.removedUser = actor, user
	return nil
}
func memberTestHandler(store MemberStore) http.Handler {
	mux := http.NewServeMux()
	MembersHandler{Store:store}.Register(mux, identity.Authenticator{Resolver:testResolver{}})
	return mux
}

func TestAddWorldMemberUsesAuthenticatedActor(t *testing.T) {
	store := &fakeMemberStore{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/members",
		strings.NewReader(`{"user_id":"123e4567-e89b-42d3-a456-426614174001","role":"resident"}`))
	rec := httptest.NewRecorder()
	memberTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated { t.Fatalf("expected 201, got %d: %s", rec.Code, rec.Body.String()) }
	if store.actor != "123e4567-e89b-42d3-a456-426614174000" { t.Fatalf("unexpected actor: %q", store.actor) }
	if store.addedUser != "123e4567-e89b-42d3-a456-426614174001" || store.addedRole != "resident" { t.Fatalf("unexpected member: %#v", store) }
}

func TestAddWorldMemberRejectsOwnerRole(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/members",
		strings.NewReader(`{"user_id":"123e4567-e89b-42d3-a456-426614174001","role":"owner"}`))
	rec := httptest.NewRecorder()
	memberTestHandler(&fakeMemberStore{}).ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest { t.Fatalf("expected 400, got %d", rec.Code) }
}

func TestRemoveWorldMemberUsesAuthenticatedActor(t *testing.T) {
	store := &fakeMemberStore{}
	req := httptest.NewRequest(http.MethodDelete, "/api/v1/worlds/123e4567-e89b-42d3-a456-426614174000/members/123e4567-e89b-42d3-a456-426614174001", nil)
	rec := httptest.NewRecorder()
	memberTestHandler(store).ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent { t.Fatalf("expected 204, got %d", rec.Code) }
	if store.actor != "123e4567-e89b-42d3-a456-426614174000" || store.removedUser != "123e4567-e89b-42d3-a456-426614174001" { t.Fatalf("unexpected removal actor/target: %#v", store) }
}
