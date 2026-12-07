package identity

import (
 "context"
 "crypto/sha256"
 "errors"
 "fmt"
 "os"
 "sync"
 "testing"
 "time"

 "github.com/danggiatri6-spec/inrealm/internal/platform"
)

func refreshTestStore(t *testing.T)(context.Context,*SQLSessionStore,string){
 t.Helper()
 dsn:=os.Getenv("DATABASE_URL");if dsn==""{t.Skip("DATABASE_URL is not set; skipping PostgreSQL integration test")}
 ctx,cancel:=context.WithTimeout(context.Background(),30*time.Second);t.Cleanup(cancel)
 db,err:=platform.OpenDatabase(ctx,dsn);if err!=nil{t.Fatalf("open test database: %v",err)}
 t.Cleanup(func(){db.Close()})
 if err:=platform.Migrate(ctx,db);err!=nil{t.Fatalf("migrate: %v",err)}
 var userID string
 if err:=db.QueryRowContext(ctx,"INSERT INTO users(email,display_name) VALUES ($1,$2) RETURNING id::text",fmt.Sprintf("refresh-%d@example.test",time.Now().UnixNano()),"Refresh User").Scan(&userID);err!=nil{t.Fatalf("create user: %v",err)}
 return ctx,&SQLSessionStore{DB:db},userID
}

func TestRefreshTokenRotationAndReuseRevokesFamily(t *testing.T){
 ctx,store,userID:=refreshTestStore(t)
 now:=time.Now()
 first,err:=store.CreateWithRefresh(ctx,userID,now.Add(15*time.Minute),now.Add(30*24*time.Hour));if err!=nil{t.Fatal(err)}
 var digestStored bool
 digest:=sha256.Sum256([]byte(first.RefreshToken))
 if err:=store.DB.QueryRowContext(ctx,"SELECT EXISTS(SELECT 1 FROM session_refresh_tokens WHERE token_hash=$1)",digest[:]).Scan(&digestStored);err!=nil{t.Fatal(err)}
 if !digestStored{t.Fatal("SHA-256 refresh token digest was not stored")}
 second,err:=store.RotateRefresh(ctx,first.RefreshToken,time.Now().Add(15*time.Minute),time.Now().Add(30*24*time.Hour));if err!=nil{t.Fatalf("rotate: %v",err)}
 if second.RefreshToken==first.RefreshToken||second.AccessToken==first.AccessToken{t.Fatal("rotation must issue new opaque access and refresh tokens")}
 if _,err:=store.Resolve(ctx,first.AccessToken);!errors.Is(err,ErrSessionNotFound){t.Fatalf("old access token must be invalid after rotation: %v",err)}
 if _,err:=store.Resolve(ctx,second.AccessToken);err!=nil{t.Fatalf("new access token must resolve: %v",err)}
 if _,err:=store.RotateRefresh(ctx,first.RefreshToken,time.Now().Add(15*time.Minute),time.Now().Add(30*24*time.Hour));!errors.Is(err,ErrRefreshTokenReuse){t.Fatalf("replay must be detected: %v",err)}
 if _,err:=store.Resolve(ctx,second.AccessToken);!errors.Is(err,ErrSessionNotFound){t.Fatalf("reuse must revoke active access session: %v",err)}
 if _,err:=store.RotateRefresh(ctx,second.RefreshToken,time.Now().Add(15*time.Minute),time.Now().Add(30*24*time.Hour));!errors.Is(err,ErrRefreshTokenNotFound){t.Fatalf("family token must be revoked after reuse: %v",err)}
}

func TestRefreshTokenConcurrentUseRevokesFamily(t *testing.T){
 ctx,store,userID:=refreshTestStore(t)
 first,err:=store.CreateWithRefresh(ctx,userID,time.Now().Add(15*time.Minute),time.Now().Add(30*24*time.Hour));if err!=nil{t.Fatal(err)}
 var wg sync.WaitGroup;errs:=make(chan error,2)
 for i:=0;i<2;i++{wg.Add(1);go func(){defer wg.Done();_,e:=store.RotateRefresh(ctx,first.RefreshToken,time.Now().Add(15*time.Minute),time.Now().Add(30*24*time.Hour));errs<-e}()}
 wg.Wait();close(errs)
 success,reuse:=0,0
 for e:=range errs{if e==nil{success++}else if errors.Is(e,ErrRefreshTokenReuse){reuse++}else{t.Fatalf("unexpected concurrent refresh error: %v",e)}}
 if success!=1||reuse!=1{t.Fatalf("expected one rotation and one replay detection; success=%d reuse=%d",success,reuse)}
}
