package identity

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"golang.org/x/crypto/bcrypt"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,32}$`)

// Fixed cost-10 bcrypt hash used for unknown/inactive accounts. It is constant
// and contains no user-specific data.
const passwordDummyHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

type PasswordAuthHandler struct {
	DB *sql.DB
	Sessions RefreshSessionStore
	AccessTTL time.Duration
	RefreshTTL time.Duration
}

type passwordCredentialsRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (h PasswordAuthHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/register", h.register)
	mux.HandleFunc("POST /api/v1/auth/login", h.login)
}

func (h PasswordAuthHandler) register(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	input, ok := decodePasswordRequest(w, r)
	if !ok { return }
	username := strings.TrimSpace(input.Username)
	if !usernamePattern.MatchString(username) || len(input.Password) < 10 || len(input.Password) > 72 {
		writeIdentityError(w, http.StatusBadRequest, "invalid_credentials_format")
		return
	}
	if h.DB == nil || h.Sessions == nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "password_auth_unavailable")
		return
	}
	allowed, err := h.allowPasswordAttempt(r, "register", strings.ToLower(username))
	if err != nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "password_auth_unavailable")
		return
	}
	if !allowed {
		writeIdentityError(w, http.StatusTooManyRequests, "too_many_attempts")
		return
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(input.Password), bcrypt.DefaultCost)
	if err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "account_creation_failed")
		return
	}
	tx, err := h.DB.BeginTx(r.Context(), nil)
	if err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "account_creation_failed")
		return
	}
	defer tx.Rollback()
	var userID string
	err = tx.QueryRowContext(r.Context(), `
		INSERT INTO users(display_name) VALUES ($1)
		RETURNING id::text
	`, username).Scan(&userID)
	if err != nil { writePasswordStoreError(w, err); return }
	_, err = tx.ExecContext(r.Context(), `
		INSERT INTO password_credentials(user_id, username, username_key, password_hash)
		VALUES ($1::uuid, $2, $3, $4)
	`, userID, username, strings.ToLower(username), hash)
	if err != nil { writePasswordStoreError(w, err); return }
	if err := tx.Commit(); err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "account_creation_failed")
		return
	}
	h.issueSession(w, r, userID)
}

func (h PasswordAuthHandler) login(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	input, ok := decodePasswordRequest(w, r)
	if !ok { return }
	username := strings.TrimSpace(input.Username)
	if username == "" || len(username) > 32 || len(input.Password) == 0 || len(input.Password) > 72 {
		writeIdentityError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	if h.DB == nil || h.Sessions == nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "password_auth_unavailable")
		return
	}
	allowed, err := h.allowPasswordAttempt(r, "login", strings.ToLower(username))
	if err != nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "password_auth_unavailable")
		return
	}
	if !allowed {
		writeIdentityError(w, http.StatusTooManyRequests, "too_many_attempts")
		return
	}
	var userID, status string
	var passwordHash []byte
	err = h.DB.QueryRowContext(r.Context(), `
		SELECT u.id::text, u.status, pc.password_hash
		FROM password_credentials pc
		JOIN users u ON u.id = pc.user_id
		WHERE pc.username_key = $1
	`, strings.ToLower(username)).Scan(&userID, &status, &passwordHash)
	if errors.Is(err, sql.ErrNoRows) || (err == nil && status != "active") {
		_ = bcrypt.CompareHashAndPassword([]byte(passwordDummyHash), []byte(input.Password))
		writeIdentityError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	if err != nil {
		writeIdentityError(w, http.StatusServiceUnavailable, "password_auth_unavailable")
		return
	}
	if bcrypt.CompareHashAndPassword(passwordHash, []byte(input.Password)) != nil {
		writeIdentityError(w, http.StatusUnauthorized, "invalid_credentials")
		return
	}
	h.issueSession(w, r, userID)
}

func (h PasswordAuthHandler) allowPasswordAttempt(r *http.Request, action, usernameKey string) (bool, error) {
	peer := strings.TrimSpace(r.RemoteAddr)
	if host, _, err := net.SplitHostPort(peer); err == nil { peer = host }
	if peer == "" { peer = "unknown" }
	limiter := SQLDeviceAuthorizationStore{DB: h.DB}
	now := time.Now()
	ipOK, err := limiter.AllowVerificationAttempt(r.Context(), "password:"+action+":ip:"+peer, now)
	if err != nil { return false, err }
	userOK, err := limiter.AllowVerificationAttempt(r.Context(), "password:"+action+":username:"+usernameKey, now)
	if err != nil { return false, err }
	return ipOK && userOK, nil
}

func (h PasswordAuthHandler) issueSession(w http.ResponseWriter, r *http.Request, userID string) {
	accessTTL := h.AccessTTL
	if accessTTL <= 0 || accessTTL > time.Hour { accessTTL = DefaultAccessTokenTTL }
	refreshTTL := h.RefreshTTL
	if refreshTTL <= accessTTL || refreshTTL > 90*24*time.Hour { refreshTTL = DefaultRefreshTokenTTL }
	now := time.Now()
	pair, err := h.Sessions.CreateWithRefresh(r.Context(), userID, now.Add(accessTTL), now.Add(refreshTTL))
	if err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "session_creation_failed")
		return
	}
	writeIdentityJSON(w, http.StatusOK, map[string]any{
		"access_token": pair.AccessToken,
		"refresh_token": pair.RefreshToken,
		"token_type": "Bearer",
		"expires_at": pair.AccessExpiresAt.Format(time.RFC3339),
		"refresh_expires_at": pair.RefreshExpiresAt.Format(time.RFC3339),
	})
}

func decodePasswordRequest(w http.ResponseWriter, r *http.Request) (passwordCredentialsRequest, bool) {
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	var input passwordCredentialsRequest
	if err := decoder.Decode(&input); err != nil {
		writeIdentityError(w, http.StatusBadRequest, "invalid_credentials_request")
		return passwordCredentialsRequest{}, false
	}
	var extra any
	if err := decoder.Decode(&extra); !errors.Is(err, io.EOF) {
		writeIdentityError(w, http.StatusBadRequest, "invalid_credentials_request")
		return passwordCredentialsRequest{}, false
	}
	return input, true
}

func writePasswordStoreError(w http.ResponseWriter, err error) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23505" {
		writeIdentityError(w, http.StatusConflict, "username_unavailable")
		return
	}
	writeIdentityError(w, http.StatusInternalServerError, "account_creation_failed")
}
