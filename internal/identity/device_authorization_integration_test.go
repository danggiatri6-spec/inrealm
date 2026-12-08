package identity

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"sync"
	"testing"
	"time"
)

func deviceAuthorizationTestStore(t *testing.T) (context.Context, *SQLDeviceAuthorizationStore, string) {
	t.Helper()
	ctx, sessions, userID := refreshTestStore(t)
	return ctx, &SQLDeviceAuthorizationStore{DB: sessions.DB}, userID
}

func createDeviceAuthorizationForTest(t *testing.T, ctx context.Context, store *SQLDeviceAuthorizationStore) (string, string, string) {
	t.Helper()
	deviceCode, _, err := newOpaqueToken()
	if err != nil {
		t.Fatal(err)
	}
	userCode, err := newUserCode()
	if err != nil {
		t.Fatal(err)
	}
	id, err := store.Create(ctx, "sl-hybrid-viewer", deviceCode, userCode, time.Now().Add(10*time.Minute), 5)
	if err != nil {
		t.Fatal(err)
	}
	return id, deviceCode, userCode
}

func TestDeviceAuthorizationStoresOnlyCodeDigestsAndIssuesOnce(t *testing.T) {
	ctx, store, userID := deviceAuthorizationTestStore(t)
	id, deviceCode, userCode := createDeviceAuthorizationForTest(t, ctx, store)

	deviceHash := sha256.Sum256([]byte(deviceCode))
	userHash := sha256.Sum256([]byte(normalizeUserCode(userCode)))
	var storedDeviceHash, storedUserHash []byte
	if err := store.DB.QueryRowContext(ctx, `SELECT device_code_hash, user_code_hash FROM device_authorizations WHERE id=$1::uuid`, id).Scan(&storedDeviceHash, &storedUserHash); err != nil {
		t.Fatal(err)
	}
	if string(storedDeviceHash) != string(deviceHash[:]) || string(storedUserHash) != string(userHash[:]) {
		t.Fatal("database must store only SHA-256 digests of raw device and user codes")
	}
	if err := store.Approve(ctx, id, userID); err != nil {
		t.Fatalf("approve device: %v", err)
	}

	pair, oauthError, _, err := store.Poll(ctx, deviceCode, "sl-hybrid-viewer", time.Now().Add(6*time.Second), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if err != nil || oauthError != "" {
		t.Fatalf("approved device poll failed: oauth_error=%q err=%v", oauthError, err)
	}
	if pair.AccessToken == "" || pair.RefreshToken == "" {
		t.Fatal("approved device must receive both opaque tokens")
	}
	if _, oauthError, _, err := store.Poll(ctx, deviceCode, "sl-hybrid-viewer", time.Now().Add(12*time.Second), DefaultAccessTokenTTL, DefaultRefreshTokenTTL); !errors.Is(err, ErrDeviceAuthorizationConsumed) || oauthError != "invalid_grant" {
		t.Fatalf("second poll must not issue tokens: oauth_error=%q err=%v", oauthError, err)
	}
	if _, err := (&SQLSessionStore{DB: store.DB}).Resolve(ctx, pair.AccessToken); err != nil {
		t.Fatalf("issued access token must resolve: %v", err)
	}
}

func TestDeviceAuthorizationConcurrentPollingIssuesExactlyOnce(t *testing.T) {
	ctx, store, userID := deviceAuthorizationTestStore(t)
	id, deviceCode, _ := createDeviceAuthorizationForTest(t, ctx, store)
	if err := store.Approve(ctx, id, userID); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Add(6 * time.Second)
	var wg sync.WaitGroup
	type result struct {
		pair TokenPair
		oauthError string
		err error
	}
	results := make(chan result, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			pair, oauthError, _, err := store.Poll(ctx, deviceCode, "sl-hybrid-viewer", now, DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
			results <- result{pair: pair, oauthError: oauthError, err: err}
		}()
	}
	wg.Wait()
	close(results)
	successes, replays := 0, 0
	for got := range results {
		if got.err == nil && got.oauthError == "" && got.pair.AccessToken != "" {
			successes++
		} else if errors.Is(got.err, ErrDeviceAuthorizationConsumed) && got.oauthError == "invalid_grant" {
			replays++
		} else {
			t.Fatalf("unexpected concurrent poll result: %#v", got)
		}
	}
	if successes != 1 || replays != 1 {
		t.Fatalf("expected one successful issuance and one replay rejection; success=%d replay=%d", successes, replays)
	}
}

func TestDeviceAuthorizationRejectsWrongClientAndRateLimitsUserCode(t *testing.T) {
	ctx, store, userID := deviceAuthorizationTestStore(t)
	id, deviceCode, _ := createDeviceAuthorizationForTest(t, ctx, store)
	if err := store.Approve(ctx, id, userID); err != nil {
		t.Fatal(err)
	}
	if _, oauthError, _, err := store.Poll(ctx, deviceCode, "another-viewer", time.Now().Add(6*time.Second), DefaultAccessTokenTTL, DefaultRefreshTokenTTL); !errors.Is(err, ErrDeviceAuthorizationNotFound) || oauthError != "invalid_grant" {
		t.Fatalf("wrong client must not poll a device grant: oauth_error=%q err=%v", oauthError, err)
	}

	peer := fmt.Sprintf("192.0.2.%d:1234", time.Now().UnixNano()%200+1)
	for i := 0; i < 10; i++ {
		allowed, err := store.AllowVerificationAttempt(ctx, peer, time.Now())
		if err != nil || !allowed {
			t.Fatalf("attempt %d should be allowed: allowed=%v err=%v", i+1, allowed, err)
		}
	}
	if allowed, err := store.AllowVerificationAttempt(ctx, peer, time.Now()); err != nil || allowed {
		t.Fatalf("eleventh attempt should be rate limited: allowed=%v err=%v", allowed, err)
	}
	if allowed, err := store.AllowVerificationAttempt(ctx, peer, time.Now().Add(16*time.Minute)); err != nil || !allowed {
		t.Fatalf("new rate-limit window should allow an attempt: allowed=%v err=%v", allowed, err)
	}
}

func TestDeviceAuthorizationExpiresBeforeTokenIssuance(t *testing.T) {
	ctx, store, userID := deviceAuthorizationTestStore(t)
	id, deviceCode, _ := createDeviceAuthorizationForTest(t, ctx, store)
	if err := store.Approve(ctx, id, userID); err != nil {
		t.Fatal(err)
	}
	_, oauthError, _, err := store.Poll(ctx, deviceCode, "sl-hybrid-viewer", time.Now().Add(11*time.Minute), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if !errors.Is(err, ErrDeviceAuthorizationExpired) || oauthError != "expired_token" {
		t.Fatalf("expired device must not issue tokens: oauth_error=%q err=%v", oauthError, err)
	}
	_, oauthError, _, err = store.Poll(ctx, deviceCode, "sl-hybrid-viewer", time.Now().Add(12*time.Minute), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if !errors.Is(err, ErrDeviceAuthorizationExpired) || oauthError != "expired_token" {
		t.Fatalf("repeated poll of expired device must retain expired_token: oauth_error=%q err=%v", oauthError, err)
	}
}

func TestDeviceAuthorizationEnforcesSlowDownAndDenial(t *testing.T) {
	ctx, store, _ := deviceAuthorizationTestStore(t)
	id, deviceCode, _ := createDeviceAuthorizationForTest(t, ctx, store)
	start := time.Now()
	_, oauthError, interval, err := store.Poll(ctx, deviceCode, "sl-hybrid-viewer", start, DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if err != nil || oauthError != "authorization_pending" || interval != 5 {
		t.Fatalf("first pending poll mismatch: oauth_error=%q interval=%d err=%v", oauthError, interval, err)
	}
	_, oauthError, interval, err = store.Poll(ctx, deviceCode, "sl-hybrid-viewer", start.Add(time.Second), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if err != nil || oauthError != "slow_down" || interval != 10 {
		t.Fatalf("early poll must increase interval: oauth_error=%q interval=%d err=%v", oauthError, interval, err)
	}
	_, oauthError, interval, err = store.Poll(ctx, deviceCode, "sl-hybrid-viewer", start.Add(12*time.Second), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if err != nil || oauthError != "authorization_pending" || interval != 10 {
		t.Fatalf("client may resume after increased interval: oauth_error=%q interval=%d err=%v", oauthError, interval, err)
	}
	if err := store.Deny(ctx, id); err != nil {
		t.Fatal(err)
	}
	_, oauthError, _, err = store.Poll(ctx, deviceCode, "sl-hybrid-viewer", start.Add(23*time.Second), DefaultAccessTokenTTL, DefaultRefreshTokenTTL)
	if err != nil || oauthError != "access_denied" {
		t.Fatalf("denied device must return access_denied: oauth_error=%q err=%v", oauthError, err)
	}
}
