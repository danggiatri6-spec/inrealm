package world

import (
 "context"
 "database/sql"
 "encoding/json"
 "errors"
 "fmt"
 "math"
 "net/http"
 "net/url"
 "strings"
 "time"
 "github.com/danggiatri6-spec/inrealm/internal/identity"
)

type RoomAudioState struct {
 AudioURL string `json:"audio_url"`
 Playing bool `json:"playing"`
 SeekMS int64 `json:"seek_ms"`
 Volume float64 `json:"volume"`
 Revision int64 `json:"revision"`
 UpdatedByUserID string `json:"updated_by_user_id,omitempty"`
 UpdatedAt time.Time `json:"updated_at"`
}
type RoomAudioInput struct {
 ExpectedRevision int64 `json:"expected_revision"`
 AudioURL string `json:"audio_url"`
 Playing bool `json:"playing"`
 SeekMS int64 `json:"seek_ms"`
 Volume float64 `json:"volume"`
}
type RoomAudioMutation struct { State RoomAudioState; Sequence int64 }
type RoomAudioStore interface {
 GetRoomAudioState(context.Context,string,string)(RoomAudioState,error)
 SetRoomAudioState(context.Context,string,string,RoomAudioInput)(RoomAudioMutation,error)
}
var (
 ErrRoomAudioForbidden=errors.New("room audio management forbidden")
 ErrRoomAudioRevision=errors.New("room audio revision conflict")
 ErrRoomAudioInvalid=errors.New("invalid room audio state")
)
func validateRoomAudioInput(in RoomAudioInput) error {
 if in.ExpectedRevision<1{return fmt.Errorf("%w: expected_revision must be positive",ErrRoomAudioInvalid)}
 if len(in.AudioURL)>2048||strings.ContainsAny(in.AudioURL,"\\ \t\r\n"){return fmt.Errorf("%w: audio_url must be at most 2048 bytes without whitespace",ErrRoomAudioInvalid)}
 if in.AudioURL!="" { u,err:=url.Parse(in.AudioURL);if err!=nil||u.Scheme!="https"||u.Host==""||u.User!=nil||u.Fragment!=""{return fmt.Errorf("%w: audio_url must be absolute HTTPS without credentials or fragment",ErrRoomAudioInvalid)} }
 if in.SeekMS<0||in.SeekMS>604800000{return fmt.Errorf("%w: seek_ms must be between 0 and 604800000",ErrRoomAudioInvalid)}
 if math.IsNaN(in.Volume)||math.IsInf(in.Volume,0)||in.Volume<0||in.Volume>1{return fmt.Errorf("%w: volume must be between 0 and 1",ErrRoomAudioInvalid)}
 if in.AudioURL==""&&(in.Playing||in.SeekMS!=0){return fmt.Errorf("%w: empty audio_url requires playing=false and seek_ms=0",ErrRoomAudioInvalid)}
 return nil
}
func roomAudioErrorCode(err error) string {
 switch {case errors.Is(err,ErrRoomAudioForbidden):return "forbidden";case errors.Is(err,ErrRoomAudioRevision):return "revision_conflict";case errors.Is(err,ErrRoomAudioInvalid):return "invalid_room_audio";default:return "room_audio_failed"}
}
func scanRoomAudio(row interface{Scan(...any)error})(RoomAudioState,error){
 var s RoomAudioState;var by sql.NullString
 err:=row.Scan(&s.AudioURL,&s.Playing,&s.SeekMS,&s.Volume,&s.Revision,&by,&s.UpdatedAt)
 if err!=nil{return RoomAudioState{},err};if by.Valid{s.UpdatedByUserID=by.String};return s,nil
}
const roomAudioColumns=`audio_url, playing, seek_ms, volume, revision, updated_by_user_id::text, updated_at`
func(s SQLStore)GetRoomAudioState(ctx context.Context,userID,instanceID string)(RoomAudioState,error){
 var sessionID string
 err:=s.DB.QueryRowContext(ctx,`SELECT ws.id::text FROM world_sessions ws
 JOIN world_instances i ON i.id=ws.instance_id AND i.world_id=ws.world_id
 WHERE ws.instance_id=$1 AND ws.user_id=$2 AND ws.status='active'
 AND ws.lease_expires_at>now() AND i.status='running'
 ORDER BY ws.last_seen_at DESC LIMIT 1`,instanceID,userID).Scan(&sessionID)
 if errors.Is(err,sql.ErrNoRows){return RoomAudioState{},ErrRoomAudioForbidden}
 if err!=nil{return RoomAudioState{},fmt.Errorf("find active room audio session: %w",err)}
 // Re-evaluate current world membership/visibility and package entitlement;
 // a previously issued session is not a durable permission after revocation.
 if err:=s.checkRuntimeSessionAccess(ctx,sessionID,userID);err!=nil{return RoomAudioState{},ErrRoomAudioForbidden}
 state,err:=scanRoomAudio(s.DB.QueryRowContext(ctx,`SELECT `+roomAudioColumns+` FROM world_instance_audio_state a
 WHERE a.instance_id=$1`,instanceID))
 if errors.Is(err,sql.ErrNoRows){return RoomAudioState{},ErrRoomAudioForbidden}
 if err!=nil{return RoomAudioState{},fmt.Errorf("read room audio state: %w",err)}
 return state,nil
}
func(s SQLStore)SetRoomAudioState(ctx context.Context,userID,instanceID string,in RoomAudioInput)(RoomAudioMutation,error){
 in.AudioURL=strings.TrimSpace(in.AudioURL);if err:=validateRoomAudioInput(in);err!=nil{return RoomAudioMutation{},err}
 tx,err:=s.DB.BeginTx(ctx,nil);if err!=nil{return RoomAudioMutation{},fmt.Errorf("begin room audio update: %w",err)};defer tx.Rollback()
 var worldID string
 err=tx.QueryRowContext(ctx,`SELECT i.world_id::text FROM world_instances i
 JOIN world_sessions ws ON ws.instance_id=i.id
 JOIN world_memberships m ON m.world_id=i.world_id AND m.user_id=ws.user_id
 WHERE i.id=$1 AND ws.user_id=$2 AND ws.status='active' AND ws.lease_expires_at>now()
 AND m.membership_role IN ('owner','admin') FOR UPDATE OF i`,instanceID,userID).Scan(&worldID)
 if errors.Is(err,sql.ErrNoRows){return RoomAudioMutation{},ErrRoomAudioForbidden};if err!=nil{return RoomAudioMutation{},fmt.Errorf("authorize room audio update: %w",err)}
 if _,err:=tx.ExecContext(ctx,`INSERT INTO world_instance_audio_state(instance_id) VALUES($1) ON CONFLICT(instance_id) DO NOTHING`,instanceID);err!=nil{return RoomAudioMutation{},err}
 state,err:=scanRoomAudio(tx.QueryRowContext(ctx,`UPDATE world_instance_audio_state SET audio_url=$3,playing=$4,seek_ms=$5,volume=$6,
 revision=revision+1,updated_by_user_id=$7,updated_at=now() WHERE instance_id=$1 AND revision=$2 RETURNING `+roomAudioColumns,
 instanceID,in.ExpectedRevision,in.AudioURL,in.Playing,in.SeekMS,in.Volume,userID))
 if errors.Is(err,sql.ErrNoRows){return RoomAudioMutation{},ErrRoomAudioRevision};if err!=nil{return RoomAudioMutation{},fmt.Errorf("persist room audio state: %w",err)}
 sequence,err:=nextEntitySequence(ctx,tx,instanceID);if err!=nil{return RoomAudioMutation{},err}
 payload,_:=json.Marshal(state)
 if _,err:=tx.ExecContext(ctx,`INSERT INTO world_instance_events(instance_id,sequence,event_type,actor_user_id,payload) VALUES($1,$2,'room.audio.state',$3,$4)`,instanceID,sequence,userID,payload);err!=nil{return RoomAudioMutation{},fmt.Errorf("append room audio event: %w",err)}
 if err:=tx.Commit();err!=nil{return RoomAudioMutation{},fmt.Errorf("commit room audio state: %w",err)}
 return RoomAudioMutation{State:state,Sequence:sequence},nil
}
type RoomAudioHandler struct{Store RoomAudioStore;Hub *PresenceHub}
func(h RoomAudioHandler)Register(mux *http.ServeMux,auth identity.Authenticator){
 mux.Handle("GET /api/v1/instances/{instanceID}/audio-state",auth.Middleware(http.HandlerFunc(h.get)))
 mux.Handle("PUT /api/v1/instances/{instanceID}/audio-state",auth.Middleware(http.HandlerFunc(h.put)))
}
func(h RoomAudioHandler)get(w http.ResponseWriter,r *http.Request){
 id:=r.PathValue("instanceID");if !uuidPattern.MatchString(id){writeError(w,http.StatusBadRequest,"invalid_instance_id","instanceID must be a UUID");return}
 p,ok:=identity.FromContext(r.Context());if !ok{writeError(w,http.StatusUnauthorized,"unauthorized","authentication required");return}
 state,err:=h.Store.GetRoomAudioState(r.Context(),p.UserID,id)
 if errors.Is(err,ErrRoomAudioForbidden){writeError(w,http.StatusForbidden,"forbidden","active world session required");return}
 if err!=nil{writeError(w,http.StatusInternalServerError,"room_audio_read_failed","could not read room audio state");return};writeJSON(w,http.StatusOK,state)
}
func(h RoomAudioHandler)put(w http.ResponseWriter,r *http.Request){
 id:=r.PathValue("instanceID");if !uuidPattern.MatchString(id){writeError(w,http.StatusBadRequest,"invalid_instance_id","instanceID must be a UUID");return}
 var in RoomAudioInput;if err:=decodeJSON(w,r,&in);err!=nil{writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return}
 p,ok:=identity.FromContext(r.Context());if !ok{writeError(w,http.StatusUnauthorized,"unauthorized","authentication required");return}
 m,err:=h.Store.SetRoomAudioState(r.Context(),p.UserID,id,in)
 switch{
 case errors.Is(err,ErrRoomAudioForbidden):writeError(w,http.StatusForbidden,"forbidden","world owner or admin with active session required")
 case errors.Is(err,ErrRoomAudioRevision):writeError(w,http.StatusConflict,"revision_conflict","room audio state changed; reload before updating")
 case errors.Is(err,ErrRoomAudioInvalid):writeError(w,http.StatusBadRequest,"invalid_room_audio",err.Error())
 case err!=nil:writeError(w,http.StatusInternalServerError,"room_audio_update_failed","could not update room audio state")
 default:
  payload,_:=json.Marshal(m.State);if h.Hub!=nil{h.Hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:"room.audio.state",WorldInstanceID:id,UserID:p.UserID,Sequence:m.Sequence,Revision:m.State.Revision,Payload:payload,At:m.State.UpdatedAt})}
  writeJSON(w,http.StatusOK,map[string]any{"state":m.State,"sequence":m.Sequence})
 }
}
