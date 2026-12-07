package identity

import (
 "context"
 "crypto/rand"
 "crypto/sha256"
 "database/sql"
 "encoding/base64"
 "encoding/json"
 "errors"
 "fmt"
 "io"
 "net/http"
 "strings"
 "time"
)

var (
 ErrRefreshTokenNotFound = errors.New("refresh token not found")
 ErrRefreshTokenReuse = errors.New("refresh token reuse detected")
)
const ( DefaultAccessTokenTTL = 15*time.Minute; DefaultRefreshTokenTTL = 30*24*time.Hour )
type TokenPair struct { AccessToken string; RefreshToken string; AccessExpiresAt time.Time; RefreshExpiresAt time.Time }
type RefreshSessionStore interface {
 CreateWithRefresh(context.Context,string,time.Time,time.Time)(TokenPair,error)
 RotateRefresh(context.Context,string,time.Time,time.Time)(TokenPair,error)
}
func newOpaqueToken()(string,[]byte,error){
 b:=make([]byte,32); if _,err:=rand.Read(b);err!=nil{return "",nil,fmt.Errorf("generate opaque token: %w",err)}
 raw:=base64.RawURLEncoding.EncodeToString(b); d:=sha256.Sum256([]byte(raw)); return raw,d[:],nil
}
func (s SQLSessionStore) CreateWithRefresh(ctx context.Context,userID string,accessExp,refreshExp time.Time)(TokenPair,error){
 userID=strings.TrimSpace(userID); now:=time.Now()
 if userID==""||!accessExp.After(now)||!refreshExp.After(accessExp){return TokenPair{},errors.New("user and ordered future token expiries are required")}
 access,ah,err:=newOpaqueToken();if err!=nil{return TokenPair{},err}; refresh,rh,err:=newOpaqueToken();if err!=nil{return TokenPair{},err}
 tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return TokenPair{},fmt.Errorf("begin session creation: %w",err)};defer tx.Rollback()
 var sid string
 err=tx.QueryRowContext(ctx,`INSERT INTO user_sessions(user_id,token_hash,expires_at) SELECT id,$2,$3 FROM users WHERE id=$1 AND status='active' RETURNING id::text`,userID,ah,accessExp.UTC()).Scan(&sid)
 if errors.Is(err,sql.ErrNoRows){return TokenPair{},ErrIdentityInactive};if err!=nil{return TokenPair{},fmt.Errorf("create access session: %w",err)}
 _,err=tx.ExecContext(ctx,`INSERT INTO session_refresh_tokens(session_id,family_id,token_hash,expires_at) VALUES ($1::uuid,gen_random_uuid(),$2,$3)`,sid,rh,refreshExp.UTC())
 if err!=nil{return TokenPair{},fmt.Errorf("create refresh token: %w",err)};if err=tx.Commit();err!=nil{return TokenPair{},fmt.Errorf("commit session creation: %w",err)}
 return TokenPair{access,refresh,accessExp.UTC(),refreshExp.UTC()},nil
}
func (s SQLSessionStore) RotateRefresh(ctx context.Context,raw string,accessExp,refreshExp time.Time)(TokenPair,error){
 raw=strings.TrimSpace(raw);if raw==""||len(raw)>128{return TokenPair{},ErrRefreshTokenNotFound}
 if !accessExp.After(time.Now())||!refreshExp.After(accessExp){return TokenPair{},errors.New("ordered future token expiries are required")}
 old:=sha256.Sum256([]byte(raw));newRefresh,rh,err:=newOpaqueToken();if err!=nil{return TokenPair{},err};newAccess,ah,err:=newOpaqueToken();if err!=nil{return TokenPair{},err}
 tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return TokenPair{},fmt.Errorf("begin refresh rotation: %w",err)};defer tx.Rollback()
 var id,sid,family string;var revoked sql.NullTime;var replacedByHash []byte;var expiry time.Time
 err=tx.QueryRowContext(ctx,`SELECT id::text,session_id::text,family_id::text,revoked_at,expires_at,replaced_by_hash FROM session_refresh_tokens WHERE token_hash=$1 FOR UPDATE`,old[:]).Scan(&id,&sid,&family,&revoked,&expiry,&replacedByHash)
 if errors.Is(err,sql.ErrNoRows){return TokenPair{},ErrRefreshTokenNotFound};if err!=nil{return TokenPair{},fmt.Errorf("lock refresh token: %w",err)}
 if revoked.Valid {
  if len(replacedByHash)==0{return TokenPair{},ErrRefreshTokenNotFound}
  if _,err=tx.ExecContext(ctx,`UPDATE session_refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE family_id=$1::uuid`,family);err!=nil{return TokenPair{},fmt.Errorf("revoke reused token family: %w",err)}
  if _,err=tx.ExecContext(ctx,`UPDATE user_sessions SET revoked_at=COALESCE(revoked_at,now()) WHERE id IN (SELECT session_id FROM session_refresh_tokens WHERE family_id=$1::uuid)`,family);err!=nil{return TokenPair{},fmt.Errorf("revoke reused family sessions: %w",err)}
  if err=tx.Commit();err!=nil{return TokenPair{},fmt.Errorf("commit reuse response: %w",err)};return TokenPair{},ErrRefreshTokenReuse
 }
 if !expiry.After(time.Now()){return TokenPair{},ErrRefreshTokenNotFound}
 var userActive,sessionRevoked,sessionUnexpired bool
 err=tx.QueryRowContext(ctx,`SELECT u.status='active',s.revoked_at IS NOT NULL,s.expires_at>now() FROM user_sessions s JOIN users u ON u.id=s.user_id WHERE s.id=$1::uuid FOR UPDATE OF s,u`,sid).Scan(&userActive,&sessionRevoked,&sessionUnexpired)
 if errors.Is(err,sql.ErrNoRows){return TokenPair{},ErrRefreshTokenNotFound};if err!=nil{return TokenPair{},fmt.Errorf("validate refresh account: %w",err)}
 if !userActive {
  if _,err=tx.ExecContext(ctx,`UPDATE session_refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE family_id=$1::uuid`,family);err!=nil{return TokenPair{},fmt.Errorf("revoke inactive account refresh family: %w",err)}
  if _,err=tx.ExecContext(ctx,`UPDATE user_sessions SET revoked_at=COALESCE(revoked_at,now()) WHERE id=$1::uuid`,sid);err!=nil{return TokenPair{},fmt.Errorf("revoke inactive account session: %w",err)}
  if err=tx.Commit();err!=nil{return TokenPair{},fmt.Errorf("commit inactive account revocation: %w",err)}
  return TokenPair{},ErrRefreshTokenNotFound
 }
 if sessionRevoked||!sessionUnexpired{return TokenPair{},ErrRefreshTokenNotFound}
 if _,err=tx.ExecContext(ctx,`UPDATE user_sessions SET token_hash=$2,expires_at=$3,created_at=now(),last_seen_at=NULL WHERE id=$1::uuid`,sid,ah,accessExp.UTC());err!=nil{return TokenPair{},fmt.Errorf("rotate access session: %w",err)}
 if _,err=tx.ExecContext(ctx,`INSERT INTO session_refresh_tokens(session_id,family_id,token_hash,expires_at) VALUES ($1::uuid,$2::uuid,$3,$4)`,sid,family,rh,refreshExp.UTC());err!=nil{return TokenPair{},fmt.Errorf("insert rotated refresh token: %w",err)}
 if _,err=tx.ExecContext(ctx,`UPDATE session_refresh_tokens SET revoked_at=now(),replaced_by_hash=$2 WHERE id=$1::uuid`,id,rh);err!=nil{return TokenPair{},fmt.Errorf("retire previous refresh token: %w",err)}
 if err=tx.Commit();err!=nil{return TokenPair{},fmt.Errorf("commit refresh rotation: %w",err)}
 return TokenPair{newAccess,newRefresh,accessExp.UTC(),refreshExp.UTC()},nil
}
type RefreshTokenHandler struct{Store RefreshSessionStore;AccessTTL,RefreshTTL time.Duration}
func(h RefreshTokenHandler)Register(mux *http.ServeMux){mux.HandleFunc("POST /api/v1/auth/refresh",h.refresh)}
func(h RefreshTokenHandler)refresh(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","no-store");w.Header().Set("Pragma","no-cache")
 if h.Store==nil{writeIdentityError(w,http.StatusServiceUnavailable,"refresh_unavailable");return}
 r.Body=http.MaxBytesReader(w,r.Body,4096);dec:=json.NewDecoder(r.Body);dec.DisallowUnknownFields()
 var input map[string]string
 if err:=dec.Decode(&input);err!=nil||strings.TrimSpace(input["refresh_token"])==""||len(input)!=1{writeIdentityError(w,http.StatusBadRequest,"invalid_refresh_request");return}
 var extra any;if err:=dec.Decode(&extra);err!=io.EOF{writeIdentityError(w,http.StatusBadRequest,"invalid_refresh_request");return}
 accessTTL:=h.AccessTTL;if accessTTL<=0||accessTTL>time.Hour{accessTTL=DefaultAccessTokenTTL}
 refreshTTL:=h.RefreshTTL;if refreshTTL<=accessTTL||refreshTTL>90*24*time.Hour{refreshTTL=DefaultRefreshTokenTTL}
 now:=time.Now();pair,err:=h.Store.RotateRefresh(r.Context(),input["refresh_token"],now.Add(accessTTL),now.Add(refreshTTL))
 if errors.Is(err,ErrRefreshTokenReuse)||errors.Is(err,ErrRefreshTokenNotFound){writeIdentityError(w,http.StatusUnauthorized,"invalid_refresh_token");return}
 if err!=nil{writeIdentityError(w,http.StatusInternalServerError,"refresh_failed");return}
 writeIdentityJSON(w,http.StatusOK,map[string]any{"access_token":pair.AccessToken,"refresh_token":pair.RefreshToken,"token_type":"Bearer","expires_at":pair.AccessExpiresAt.Format(time.RFC3339),"refresh_expires_at":pair.RefreshExpiresAt.Format(time.RFC3339)})
}
