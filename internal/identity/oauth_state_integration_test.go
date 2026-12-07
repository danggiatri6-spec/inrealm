package identity

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/platform"
)

func TestSQLOAuthLoginStateIsSingleUseAndStoresOnlyHashes(t *testing.T) {
	dsn:=os.Getenv("DATABASE_URL")
	if dsn=="" { t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test") }
	ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second)
	defer cancel()
	db,err:=platform.OpenDatabase(ctx,dsn)
	if err!=nil { t.Fatalf("open test database: %v",err) }
	defer db.Close()
	if err:=platform.Migrate(ctx,db); err!=nil { t.Fatalf("apply migrations: %v",err) }

	rawState,err:=GenerateOAuthRandomValue(32)
	if err!=nil { t.Fatal(err) }
	nonce,err:=GenerateOAuthRandomValue(32)
	if err!=nil { t.Fatal(err) }
	cipher,err:=NewOAuthStateCipher(make([]byte,32))
	if err!=nil { t.Fatal(err) }
	store:=SQLOAuthLoginStateStore{DB:db,Cipher:cipher}
	want:=OAuthLoginState{ProviderKey:"test-provider",NonceHash:OAuthValueHash(nonce),PKCEVerifier:"test-pkce-verifier",ExpiresAt:time.Now().Add(5*time.Minute)}
	if err:=store.Create(ctx,rawState,want); err!=nil { t.Fatalf("create OAuth state: %v",err) }
	var rawStateCount int
	if err:=db.QueryRowContext(ctx,"SELECT count(*) FROM oauth_login_states WHERE state_hash=$1",[]byte(rawState)).Scan(&rawStateCount); err!=nil { t.Fatal(err) }
	if rawStateCount!=0 { t.Fatal("raw state must never be stored") }
	var storedVerifier []byte
	if err:=db.QueryRowContext(ctx,"SELECT pkce_verifier_encrypted FROM oauth_login_states WHERE state_hash=$1",OAuthValueHash(rawState)).Scan(&storedVerifier); err!=nil { t.Fatal(err) }
	if string(storedVerifier)==want.PKCEVerifier { t.Fatal("PKCE verifier must never be stored in plaintext") }
	decrypted,err:=cipher.Decrypt(storedVerifier)
	if err!=nil || decrypted!=want.PKCEVerifier { t.Fatalf("stored PKCE verifier did not decrypt: %v",err) }
	got,err:=store.Consume(ctx,rawState)
	if err!=nil { t.Fatalf("consume OAuth state: %v",err) }
	if got.ProviderKey!=want.ProviderKey || got.PKCEVerifier!=want.PKCEVerifier || string(got.NonceHash)!=string(want.NonceHash) { t.Fatalf("consumed state mismatch: %#v",got) }
	if _,err:=store.Consume(ctx,rawState); !errors.Is(err,ErrOAuthStateNotFound) { t.Fatalf("second consume must fail, got %v",err) }
	if _,err:=store.Consume(ctx,fmt.Sprintf("%s-invalid",rawState)); !errors.Is(err,ErrOAuthStateNotFound) { t.Fatalf("unknown state must fail, got %v",err) }
}
