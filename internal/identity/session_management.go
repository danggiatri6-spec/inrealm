package identity

import (
 "context"
 "crypto/sha256"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "net/http"
 "regexp"
 "strings"
 "time"
)

type SessionInfo struct {
 ID string `json:"id"`
 CreatedAt time.Time `json:"created_at"`
 ExpiresAt time.Time `json:"expires_at"`
 LastSeenAt *time.Time `json:"last_seen_at,omitempty"`
 Current bool `json:"current"`
}
type SessionManagementStore interface {
 ListSessions(context.Context,string,string)([]SessionInfo,error)
 RevokeSession(context.Context,string,string)error
 RevokeOtherSessions(context.Context,string,string)error
}
func(s SQLSessionStore) ListSessions(ctx context.Context,userID,rawCurrent string)([]SessionInfo,error){
 d:=sha256.Sum256([]byte(strings.TrimSpace(rawCurrent)))
 rows,err:=s.DB.QueryContext(ctx,`SELECT id::text,created_at,expires_at,last_seen_at,token_hash=$2 FROM user_sessions WHERE user_id=$1 AND revoked_at IS NULL AND expires_at>now() ORDER BY created_at DESC`,userID,d[:])
 if err!=nil{return nil,fmt.Errorf("list sessions: %w",err)}
 defer rows.Close();items:=make([]SessionInfo,0)
 for rows.Next(){var item SessionInfo;var last sql.NullTime
  if err:=rows.Scan(&item.ID,&item.CreatedAt,&item.ExpiresAt,&last,&item.Current);err!=nil{return nil,fmt.Errorf("scan session: %w",err)}
  if last.Valid{v:=last.Time;item.LastSeenAt=&v};items=append(items,item)
 }
 if err:=rows.Err();err!=nil{return nil,fmt.Errorf("iterate sessions: %w",err)}
 return items,nil
}
func(s SQLSessionStore) RevokeSession(ctx context.Context,userID,sessionID string)error{
 tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return fmt.Errorf("begin session revoke: %w",err)};defer tx.Rollback()
 var id string
 if err:=tx.QueryRowContext(ctx,`SELECT id::text FROM user_sessions WHERE id=$1::uuid AND user_id=$2 AND revoked_at IS NULL`,sessionID,userID).Scan(&id);err!=nil{
  if errors.Is(err,sql.ErrNoRows){return ErrSessionNotFound};return fmt.Errorf("find session: %w",err)
 }
 if _,err:=tx.ExecContext(ctx,`UPDATE session_refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE session_id=$1::uuid`,id);err!=nil{return fmt.Errorf("revoke refresh tokens: %w",err)}
 if _,err:=tx.ExecContext(ctx,`UPDATE user_sessions SET revoked_at=now() WHERE id=$1::uuid AND revoked_at IS NULL`,id);err!=nil{return fmt.Errorf("revoke session: %w",err)}
 if err:=tx.Commit();err!=nil{return fmt.Errorf("commit session revoke: %w",err)};return nil
}
func(s SQLSessionStore) RevokeOtherSessions(ctx context.Context,userID,rawCurrent string)error{
 d:=sha256.Sum256([]byte(strings.TrimSpace(rawCurrent)))
 tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return fmt.Errorf("begin revoke other sessions: %w",err)};defer tx.Rollback()
 var currentID string
 if err:=tx.QueryRowContext(ctx,`SELECT id::text FROM user_sessions WHERE user_id=$1 AND token_hash=$2 AND revoked_at IS NULL AND expires_at>now()`,userID,d[:]).Scan(&currentID);err!=nil{
  if errors.Is(err,sql.ErrNoRows){return ErrSessionNotFound};return fmt.Errorf("find current session: %w",err)
 }
 if _,err:=tx.ExecContext(ctx,`UPDATE session_refresh_tokens SET revoked_at=COALESCE(revoked_at,now()) WHERE session_id IN (SELECT id FROM user_sessions WHERE user_id=$1 AND id<>$2::uuid)`,userID,currentID);err!=nil{return fmt.Errorf("revoke other refresh tokens: %w",err)}
 if _,err:=tx.ExecContext(ctx,`UPDATE user_sessions SET revoked_at=now() WHERE user_id=$1 AND id<>$2::uuid AND revoked_at IS NULL`,userID,currentID);err!=nil{return fmt.Errorf("revoke other sessions: %w",err)}
 if err:=tx.Commit();err!=nil{return fmt.Errorf("commit revoke other sessions: %w",err)};return nil
}

type SessionManagementHandler struct{Store SessionManagementStore}
var sessionIDPattern=regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
func(h SessionManagementHandler)Register(mux *http.ServeMux,auth Authenticator){
 mux.Handle("GET /api/v1/auth/sessions",auth.Middleware(http.HandlerFunc(h.list)))
 mux.Handle("DELETE /api/v1/auth/sessions/{sessionID}",auth.Middleware(http.HandlerFunc(h.revoke)))
 mux.Handle("POST /api/v1/auth/sessions/revoke-others",auth.Middleware(http.HandlerFunc(h.revokeOthers)))
}
func(h SessionManagementHandler)current(w http.ResponseWriter,r *http.Request)(Principal,string,bool){
 p,ok:=FromContext(r.Context());if !ok{writeIdentityError(w,http.StatusUnauthorized,"unauthorized");return Principal{},"",false}
 parts:=strings.Fields(r.Header.Get("Authorization"));if len(parts)!=2||!strings.EqualFold(parts[0],"Bearer"){writeIdentityError(w,http.StatusUnauthorized,"unauthorized");return Principal{},"",false}
 return p,parts[1],true
}
func(h SessionManagementHandler)list(w http.ResponseWriter,r *http.Request){
 w.Header().Set("Cache-Control","no-store")
 if h.Store==nil{writeIdentityError(w,http.StatusServiceUnavailable,"session_store_unavailable");return}
 p,token,ok:=h.current(w,r);if !ok{return}
 items,err:=h.Store.ListSessions(r.Context(),p.UserID,token);if err!=nil{writeIdentityError(w,http.StatusInternalServerError,"session_list_failed");return}
 writeIdentityJSON(w,http.StatusOK,map[string]any{"items":items})
}
func(h SessionManagementHandler)revoke(w http.ResponseWriter,r *http.Request){
 if h.Store==nil{writeIdentityError(w,http.StatusServiceUnavailable,"session_store_unavailable");return}
 p,_,ok:=h.current(w,r);if !ok{return}
 id:=strings.TrimSpace(r.PathValue("sessionID"));if !sessionIDPattern.MatchString(id){writeIdentityError(w,http.StatusBadRequest,"invalid_session_id");return}
 if err:=h.Store.RevokeSession(r.Context(),p.UserID,id);err!=nil{if errors.Is(err,ErrSessionNotFound){writeIdentityError(w,http.StatusNotFound,"session_not_found");return};writeIdentityError(w,http.StatusInternalServerError,"session_revoke_failed");return}
 w.WriteHeader(http.StatusNoContent)
}
func(h SessionManagementHandler)revokeOthers(w http.ResponseWriter,r *http.Request){
 if h.Store==nil{writeIdentityError(w,http.StatusServiceUnavailable,"session_store_unavailable");return}
 p,token,ok:=h.current(w,r);if !ok{return}
 if err:=h.Store.RevokeOtherSessions(r.Context(),p.UserID,token);err!=nil{if errors.Is(err,ErrSessionNotFound){writeIdentityError(w,http.StatusUnauthorized,"current_session_not_found");return};writeIdentityError(w,http.StatusInternalServerError,"session_revoke_failed");return}
 w.WriteHeader(http.StatusNoContent)
}
var _ = json.Valid
