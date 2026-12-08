package identity

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func passwordRequest(t *testing.T, handler http.Handler, path, body string, peer string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = peer
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func TestPasswordAuthRegisterLoginAndRejectsInvalidCredentials(t *testing.T) {
	ctx, sessions, _ := refreshTestStore(t)
	_ = ctx
	mux := http.NewServeMux()
	PasswordAuthHandler{DB:sessions.DB, Sessions:sessions}.Register(mux)
	peer := fmt.Sprintf("198.51.100.%d:4321", time.Now().UnixNano()%200+1)

	register := passwordRequest(t, mux, "/api/v1/auth/register", `{"username":"Test_User","password":"correct-horse-battery"}`, peer)
	if register.Code != http.StatusOK { t.Fatalf("register status=%d body=%s", register.Code, register.Body.String()) }
	if register.Header().Get("Cache-Control") != "no-store" { t.Fatal("registration response must be no-store") }
	var pair TokenPair
	var response map[string]any
	if err := json.Unmarshal(register.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	if response["access_token"] == nil || response["refresh_token"] == nil { t.Fatalf("missing session tokens: %#v", response) }

	login := passwordRequest(t, mux, "/api/v1/auth/login", `{"username":"test_user","password":"correct-horse-battery"}`, peer)
	if login.Code != http.StatusOK { t.Fatalf("case-insensitive login status=%d body=%s", login.Code, login.Body.String()) }
	if err := json.Unmarshal(login.Body.Bytes(), &response); err != nil { t.Fatal(err) }
	if response["access_token"] == nil || response["refresh_token"] == nil { t.Fatalf("login did not issue tokens: %#v", response) }

	wrong := passwordRequest(t, mux, "/api/v1/auth/login", `{"username":"test_user","password":"incorrect-password"}`, peer)
	if wrong.Code != http.StatusUnauthorized { t.Fatalf("wrong password status=%d body=%s", wrong.Code, wrong.Body.String()) }
	unknown := passwordRequest(t, mux, "/api/v1/auth/login", `{"username":"missing_user","password":"incorrect-password"}`, peer)
	if unknown.Code != http.StatusUnauthorized { t.Fatalf("unknown username status=%d body=%s", unknown.Code, unknown.Body.String()) }
	duplicate := passwordRequest(t, mux, "/api/v1/auth/register", `{"username":"test_user","password":"another-valid-password"}`, peer)
	if duplicate.Code != http.StatusConflict { t.Fatalf("case-insensitive duplicate status=%d body=%s", duplicate.Code, duplicate.Body.String()) }
}

func TestPasswordAuthRejectsMalformedAndWeakRequests(t *testing.T) {
	mux := http.NewServeMux()
	PasswordAuthHandler{}.Register(mux)
	badJSON := passwordRequest(t, mux, "/api/v1/auth/register", `{"username":`, "198.51.100.10:1234")
	if badJSON.Code != http.StatusBadRequest { t.Fatalf("malformed JSON status=%d", badJSON.Code) }
	weak := passwordRequest(t, mux, "/api/v1/auth/register", `{"username":"valid_user","password":"short"}`, "198.51.100.11:1234")
	if weak.Code != http.StatusBadRequest { t.Fatalf("weak password status=%d", weak.Code) }
	unknownField := passwordRequest(t, mux, "/api/v1/auth/register", `{"username":"valid_user","password":"long-enough-password","admin":true}`, "198.51.100.12:1234")
	if unknownField.Code != http.StatusBadRequest { t.Fatalf("unknown field status=%d", unknownField.Code) }
}
