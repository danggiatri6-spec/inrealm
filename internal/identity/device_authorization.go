package identity

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/base32"
	"errors"
	"fmt"
	"net"
	"net/http"
	"mime"
	"net/url"
	"strings"
	"time"
)

type DeviceAuthorizationStore interface {
	Create(context.Context, string, string, string, time.Time, int) (string, error)
	LookupUserCode(context.Context, string) (string, error)
	Approve(context.Context, string, string) error
	Deny(context.Context, string) error
	AllowVerificationAttempt(context.Context, string, time.Time) (bool, error)
	Poll(context.Context, string, string, time.Time, time.Duration, time.Duration) (TokenPair, string, int, error)
}

type SQLDeviceAuthorizationStore struct{ DB *sql.DB }

var (
	ErrDeviceAuthorizationNotFound = errors.New("device authorization not found")
	ErrDeviceAuthorizationExpired  = errors.New("device authorization expired")
	ErrDeviceAuthorizationConsumed = errors.New("device authorization already consumed")
)

func parseDeviceForm(w http.ResponseWriter, r *http.Request, maxBytes int64) bool {
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/x-www-form-urlencoded" || r.URL.RawQuery != "" {
		return false
	}
	return r.ParseForm() == nil
}

func singleFormValue(r *http.Request, key string) (string, bool) {
	values := r.PostForm[key]
	if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
		return "", false
	}
	return values[0], true
}

func normalizeUserCode(value string) string {
	value = strings.ToUpper(strings.TrimSpace(value))
	value = strings.ReplaceAll(value, "-", "")
	return value
}

func newUserCode() (string, error) {
	value := make([]byte, 5)
	if _, err := rand.Read(value); err != nil {
		return "", fmt.Errorf("generate device user code: %w", err)
	}
	encoded := base32.NewEncoding("0123456789ABCDEFGHJKMNPQRSTVWXYZ").WithPadding(base32.NoPadding).EncodeToString(value)
	return encoded[:4] + "-" + encoded[4:], nil
}

func (s SQLDeviceAuthorizationStore) Create(ctx context.Context, clientID, rawDeviceCode, rawUserCode string, expiresAt time.Time, interval int) (string, error) {
	if s.DB == nil || strings.TrimSpace(clientID) == "" || len(clientID) > 128 || strings.TrimSpace(rawDeviceCode) == "" || normalizeUserCode(rawUserCode) == "" ||
		!expiresAt.After(time.Now()) || interval < 5 || interval > 1800 {
		return "", errors.New("valid device codes, future expiry and polling interval are required")
	}
	if _, err := s.DB.ExecContext(ctx, `DELETE FROM device_authorizations WHERE expires_at < now() - interval '1 day' AND status IN ('expired', 'denied', 'consumed')`); err != nil {
		return "", fmt.Errorf("prune old device authorizations: %w", err)
	}
	deviceHash := sha256.Sum256([]byte(rawDeviceCode))
	userHash := sha256.Sum256([]byte(normalizeUserCode(rawUserCode)))
	var id string
	err := s.DB.QueryRowContext(ctx, `
		INSERT INTO device_authorizations(client_id, device_code_hash, user_code_hash, expires_at, interval_seconds)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING id::text
	`, clientID, deviceHash[:], userHash[:], expiresAt.UTC(), interval).Scan(&id)
	if err != nil {
		return "", fmt.Errorf("create device authorization: %w", err)
	}
	return id, nil
}

func (s SQLDeviceAuthorizationStore) LookupUserCode(ctx context.Context, rawUserCode string) (string, error) {
	normalized := normalizeUserCode(rawUserCode)
	if len(normalized) != 8 {
		return "", ErrDeviceAuthorizationNotFound
	}
	digest := sha256.Sum256([]byte(normalized))
	var id string
	err := s.DB.QueryRowContext(ctx, `
		SELECT id::text FROM device_authorizations
		WHERE user_code_hash = $1 AND status = 'pending' AND expires_at > now()
	`, digest[:]).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrDeviceAuthorizationNotFound
	}
	if err != nil {
		return "", fmt.Errorf("lookup device user code: %w", err)
	}
	return id, nil
}

func (s SQLDeviceAuthorizationStore) Approve(ctx context.Context, id, userID string) error {
	result, err := s.DB.ExecContext(ctx, `
		UPDATE device_authorizations
		SET status = 'approved', user_id = $2::uuid, approved_at = now()
		WHERE id = $1::uuid AND status = 'pending' AND expires_at > now()
		  AND EXISTS (SELECT 1 FROM users WHERE id = $2::uuid AND status = 'active')
	`, id, userID)
	if err != nil {
		return fmt.Errorf("approve device authorization: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check device authorization approval: %w", err)
	}
	if rows == 0 {
		return ErrDeviceAuthorizationNotFound
	}
	return nil
}

func (s SQLDeviceAuthorizationStore) Deny(ctx context.Context, id string) error {
	result, err := s.DB.ExecContext(ctx, `
		UPDATE device_authorizations SET status='denied'
		WHERE id=$1::uuid AND status='pending' AND expires_at > now()
	`, id)
	if err != nil {
		return fmt.Errorf("deny device authorization: %w", err)
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("check device authorization denial: %w", err)
	}
	if rows == 0 {
		return ErrDeviceAuthorizationNotFound
	}
	return nil
}

func (s SQLDeviceAuthorizationStore) AllowVerificationAttempt(ctx context.Context, peer string, now time.Time) (bool, error) {
	host, _, err := net.SplitHostPort(peer)
	if err == nil {
		peer = host
	}
	if strings.TrimSpace(peer) == "" {
		peer = "unknown"
	}
	digest := sha256.Sum256([]byte(peer))
	var attempts int
	err = s.DB.QueryRowContext(ctx, `
		INSERT INTO device_authorization_attempt_limits(peer_hash, window_started_at, attempts)
		VALUES ($1, $2, 1)
		ON CONFLICT (peer_hash) DO UPDATE SET
			attempts = CASE
				WHEN device_authorization_attempt_limits.window_started_at <= $2 - interval '15 minutes' THEN 1
				ELSE device_authorization_attempt_limits.attempts + 1
			END,
			window_started_at = CASE
				WHEN device_authorization_attempt_limits.window_started_at <= $2 - interval '15 minutes' THEN $2
				ELSE device_authorization_attempt_limits.window_started_at
			END
		RETURNING attempts
	`, digest[:], now.UTC()).Scan(&attempts)
	if err != nil {
		return false, fmt.Errorf("rate limit device verification: %w", err)
	}
	if attempts == 1 {
		_, _ = s.DB.ExecContext(ctx, `DELETE FROM device_authorization_attempt_limits WHERE window_started_at < $1 - interval '1 day'`, now.UTC())
	}
	return attempts <= 10, nil
}

func (s SQLDeviceAuthorizationStore) Poll(ctx context.Context, rawDeviceCode, clientID string, now time.Time, accessTTL, refreshTTL time.Duration) (TokenPair, string, int, error) {
	rawDeviceCode = strings.TrimSpace(rawDeviceCode)
	if rawDeviceCode == "" || len(rawDeviceCode) > 128 {
		return TokenPair{}, "invalid_grant", 0, ErrDeviceAuthorizationNotFound
	}
	if accessTTL <= 0 || accessTTL > time.Hour {
		accessTTL = DefaultAccessTokenTTL
	}
	if refreshTTL <= accessTTL || refreshTTL > 90*24*time.Hour {
		refreshTTL = DefaultRefreshTokenTTL
	}
	digest := sha256.Sum256([]byte(rawDeviceCode))
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return TokenPair{}, "", 0, fmt.Errorf("begin device token poll: %w", err)
	}
	defer tx.Rollback()

	var id, status, storedClientID string
	var userID sql.NullString
	var interval int
	var lastPoll sql.NullTime
	var expiry time.Time
	err = tx.QueryRowContext(ctx, `
		SELECT id::text, status, user_id::text, interval_seconds, last_polled_at, expires_at, client_id
		FROM device_authorizations WHERE device_code_hash = $1 FOR UPDATE
	`, digest[:]).Scan(&id, &status, &userID, &interval, &lastPoll, &expiry, &storedClientID)
	if errors.Is(err, sql.ErrNoRows) {
		return TokenPair{}, "invalid_grant", 0, ErrDeviceAuthorizationNotFound
	}
	if err != nil {
		return TokenPair{}, "", 0, fmt.Errorf("lock device authorization: %w", err)
	}
	if storedClientID != clientID || strings.TrimSpace(clientID) == "" {
		return TokenPair{}, "invalid_grant", interval, ErrDeviceAuthorizationNotFound
	}
	if status == "consumed" {
		return TokenPair{}, "invalid_grant", interval, ErrDeviceAuthorizationConsumed
	}
	if status == "expired" {
		return TokenPair{}, "expired_token", interval, ErrDeviceAuthorizationExpired
	}
	if status == "denied" {
		return TokenPair{}, "access_denied", interval, nil
	}
	if !expiry.After(now) {
		if _, err := tx.ExecContext(ctx, `UPDATE device_authorizations SET status='expired' WHERE id=$1::uuid`, id); err != nil {
			return TokenPair{}, "", interval, fmt.Errorf("expire device authorization: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return TokenPair{}, "", interval, fmt.Errorf("commit device expiry: %w", err)
		}
		return TokenPair{}, "expired_token", interval, ErrDeviceAuthorizationExpired
	}
	if lastPoll.Valid && now.Before(lastPoll.Time.Add(time.Duration(interval)*time.Second)) {
		if interval < 1800 {
			interval += 5
		}
		if _, err := tx.ExecContext(ctx, `UPDATE device_authorizations SET interval_seconds=$2, last_polled_at=$3 WHERE id=$1::uuid`, id, interval, now.UTC()); err != nil {
			return TokenPair{}, "", interval, fmt.Errorf("increase device polling interval: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return TokenPair{}, "", interval, fmt.Errorf("commit slow-down response: %w", err)
		}
		return TokenPair{}, "slow_down", interval, nil
	}
	if status == "pending" {
		if _, err := tx.ExecContext(ctx, `UPDATE device_authorizations SET last_polled_at=$2 WHERE id=$1::uuid`, id, now.UTC()); err != nil {
			return TokenPair{}, "", interval, fmt.Errorf("record device poll: %w", err)
		}
		if err := tx.Commit(); err != nil {
			return TokenPair{}, "", interval, fmt.Errorf("commit pending poll: %w", err)
		}
		return TokenPair{}, "authorization_pending", interval, nil
	}
	if status != "approved" || !userID.Valid {
		return TokenPair{}, "invalid_grant", interval, ErrDeviceAuthorizationNotFound
	}

	accessToken, accessHash, err := newOpaqueToken()
	if err != nil {
		return TokenPair{}, "", interval, err
	}
	refreshToken, refreshHash, err := newOpaqueToken()
	if err != nil {
		return TokenPair{}, "", interval, err
	}
	accessExpiry := now.Add(accessTTL).UTC()
	refreshExpiry := now.Add(refreshTTL).UTC()
	var sessionID string
	err = tx.QueryRowContext(ctx, `
		INSERT INTO user_sessions(user_id, token_hash, expires_at)
		SELECT id, $2, $3 FROM users WHERE id=$1::uuid AND status='active'
		RETURNING id::text
	`, userID.String, accessHash, accessExpiry).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		_, _ = tx.ExecContext(ctx, `UPDATE device_authorizations SET status='denied' WHERE id=$1::uuid`, id)
		if commitErr := tx.Commit(); commitErr != nil {
			return TokenPair{}, "", interval, fmt.Errorf("commit inactive-account denial: %w", commitErr)
		}
		return TokenPair{}, "access_denied", interval, nil
	}
	if err != nil {
		return TokenPair{}, "", interval, fmt.Errorf("create device access session: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO session_refresh_tokens(session_id, family_id, token_hash, expires_at)
		VALUES ($1::uuid, gen_random_uuid(), $2, $3)
	`, sessionID, refreshHash, refreshExpiry); err != nil {
		return TokenPair{}, "", interval, fmt.Errorf("create device refresh token: %w", err)
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE device_authorizations SET status='consumed', consumed_at=now(), last_polled_at=$2
		WHERE id=$1::uuid AND status='approved'
	`, id, now.UTC()); err != nil {
		return TokenPair{}, "", interval, fmt.Errorf("consume device authorization: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return TokenPair{}, "", interval, fmt.Errorf("commit device token issuance: %w", err)
	}
	return TokenPair{AccessToken: accessToken, RefreshToken: refreshToken, AccessExpiresAt: accessExpiry, RefreshExpiresAt: refreshExpiry}, "", interval, nil
}

type DeviceAuthorizationHandler struct {
	Store DeviceAuthorizationStore
	ClientID string
	PublicBaseURL string
	TTL time.Duration
	Interval int
}

func (h DeviceAuthorizationHandler) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/v1/auth/device/code", h.create)
	mux.HandleFunc("POST /api/v1/auth/device/token", h.token)
}

func (h DeviceAuthorizationHandler) create(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	base := strings.TrimRight(strings.TrimSpace(h.PublicBaseURL), "/")
	parsedBase, parseErr := url.Parse(base)
	if h.Store == nil || strings.TrimSpace(h.ClientID) == "" || len(h.ClientID) > 128 ||
		parseErr != nil || parsedBase == nil || parsedBase.Scheme != "https" ||
		parsedBase.Host == "" || parsedBase.User != nil || parsedBase.RawQuery != "" || parsedBase.Fragment != "" {
		writeIdentityError(w, http.StatusServiceUnavailable, "device_authorization_unavailable")
		return
	}
	if !parseDeviceForm(w, r, 4096) || len(r.PostForm) != 1 {
		writeDeviceOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	clientID, ok := singleFormValue(r, "client_id")
	if !ok || clientID != h.ClientID {
		writeDeviceOAuthError(w, http.StatusBadRequest, "invalid_client")
		return
	}
	ttl := h.TTL
	if ttl <= 0 || ttl > 30*time.Minute {
		ttl = 10 * time.Minute
	}
	interval := h.Interval
	if interval < 5 || interval > 1800 {
		interval = 5
	}
	deviceCode, _, err := newOpaqueToken()
	if err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "device_authorization_failed")
		return
	}
	userCode, err := newUserCode()
	if err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "device_authorization_failed")
		return
	}
	if _, err := h.Store.Create(r.Context(), h.ClientID, deviceCode, userCode, time.Now().Add(ttl), interval); err != nil {
		writeIdentityError(w, http.StatusInternalServerError, "device_authorization_failed")
		return
	}
	writeIdentityJSON(w, http.StatusOK, map[string]any{
		"device_code": deviceCode,
		"user_code": userCode,
		"verification_uri": base + "/api/v1/auth/device/verify/primary",
		"expires_in": int(ttl.Seconds()),
		"interval": interval,
	})
}

func (h DeviceAuthorizationHandler) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Pragma", "no-cache")
	if h.Store == nil {
		writeDeviceOAuthError(w, http.StatusServiceUnavailable, "server_error")
		return
	}
	if !parseDeviceForm(w, r, 4096) || len(r.PostForm) != 3 {
		writeDeviceOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	clientID, clientOK := singleFormValue(r, "client_id")
	grantType, grantOK := singleFormValue(r, "grant_type")
	deviceCode, deviceOK := singleFormValue(r, "device_code")
	if !clientOK || clientID != h.ClientID {
		writeDeviceOAuthError(w, http.StatusBadRequest, "invalid_client")
		return
	}
	if !grantOK || grantType != "urn:ietf:params:oauth:grant-type:device_code" || !deviceOK {
		writeDeviceOAuthError(w, http.StatusBadRequest, "invalid_request")
		return
	}
	pair, oauthError, interval, err := h.Store.Poll(r.Context(), deviceCode, h.ClientID, time.Now(), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if err != nil && oauthError == "" {
		writeDeviceOAuthError(w, http.StatusInternalServerError, "server_error")
		return
	}
	if oauthError != "" {
		if oauthError == "authorization_pending" || oauthError == "slow_down" {
			w.Header().Set("X-Device-Poll-Interval", fmt.Sprint(interval))
		}
		writeDeviceOAuthError(w, http.StatusBadRequest, oauthError)
		return
	}
	writeIdentityJSON(w, http.StatusOK, map[string]any{
		"access_token": pair.AccessToken,
		"refresh_token": pair.RefreshToken,
		"token_type": "Bearer",
		"expires_in": int(time.Until(pair.AccessExpiresAt).Seconds()),
		"refresh_expires_at": pair.RefreshExpiresAt.Format(time.RFC3339),
	})
}

func writeDeviceOAuthError(w http.ResponseWriter, status int, code string) {
	writeIdentityJSON(w, status, map[string]string{"error": code})
}
