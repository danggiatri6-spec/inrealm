package world

import (
 "context"
 "errors"
 "math"
 "net/http"
 "net/http/httptest"
 "strings"
 "sync"
 "testing"
 "time"
 "github.com/gorilla/websocket"
)

func TestValidateRoomAudioInput(t *testing.T) {
 valid:=RoomAudioInput{ExpectedRevision:1,AudioURL:"https://media.example.test/room.mp3",Playing:true,SeekMS:1200,Volume:0.65}
 if err:=validateRoomAudioInput(valid);err!=nil{t.Fatalf("valid audio state rejected: %v",err)}
 invalid:=[]RoomAudioInput{
  {ExpectedRevision:1,AudioURL:"http://media.example.test/a.mp3",Volume:0.5},
  {ExpectedRevision:1,AudioURL:"https://user:pass@media.example.test/a.mp3",Volume:0.5},
  {ExpectedRevision:1,AudioURL:"https://media.example.test/a.mp3#fragment",Volume:0.5},
  {ExpectedRevision:1,AudioURL:"https://media.example.test/a.mp3",SeekMS:-1,Volume:0.5},
  {ExpectedRevision:1,AudioURL:"https://media.example.test/a.mp3",Volume:math.NaN()},
  {ExpectedRevision:1,AudioURL:"https://media.example.test/a.mp3",Volume:1.01},
  {ExpectedRevision:0,AudioURL:"https://media.example.test/a.mp3",Volume:0.5},
  {ExpectedRevision:1,AudioURL:"",Playing:true,Volume:0.5},
 }
 for i,in:=range invalid{if err:=validateRoomAudioInput(in);!errors.Is(err,ErrRoomAudioInvalid){t.Errorf("case %d: expected invalid state, got %v",i,err)}}
}

type fakeRoomAudioStore struct{mu sync.Mutex;state RoomAudioState;owner string;sequence int64}
func(s *fakeRoomAudioStore)GetRoomAudioState(context.Context,string,string)(RoomAudioState,error){s.mu.Lock();defer s.mu.Unlock();return s.state,nil}
func(s *fakeRoomAudioStore)SetRoomAudioState(_ context.Context,userID,_ string,in RoomAudioInput)(RoomAudioMutation,error){
 s.mu.Lock();defer s.mu.Unlock()
 if userID!=s.owner{return RoomAudioMutation{},ErrRoomAudioForbidden}
 if in.ExpectedRevision!=s.state.Revision{return RoomAudioMutation{},ErrRoomAudioRevision}
 if err:=validateRoomAudioInput(in);err!=nil{return RoomAudioMutation{},err}
 s.state.AudioURL=in.AudioURL;s.state.Playing=in.Playing;s.state.SeekMS=in.SeekMS;s.state.Volume=in.Volume
 s.state.Revision++;s.state.UpdatedByUserID=userID;s.state.UpdatedAt=time.Now().UTC();s.sequence++
 return RoomAudioMutation{State:s.state,Sequence:s.sequence},nil
}

func TestTwoClientsReceiveRoomAudioStateAndBroadcast(t *testing.T) {
 instanceID:="11111111-1111-4111-8111-111111111111"
 tickets:=&testTicketStore{tickets:map[string]PresencePrincipal{
  "ticket-a":{WorldInstanceID:instanceID,SessionID:"session-a",UserID:"user-a"},
  "ticket-b":{WorldInstanceID:instanceID,SessionID:"session-b",UserID:"user-b"},
 }}
 audio:=&fakeRoomAudioStore{owner:"user-a",state:RoomAudioState{Volume:0.7,Revision:1,UpdatedAt:time.Now().UTC()}}
 hub:=NewPresenceHub()
 handler:=RuntimeHandler{Store:tickets,Audio:audio,Hub:hub}
 mux:=http.NewServeMux()
 mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime",handler.realtime)
 server:=httptest.NewServer(mux);defer server.Close()
 wsURL:="ws"+strings.TrimPrefix(server.URL,"http")+"/api/v1/instances/"+instanceID+"/realtime"
 dial:=func(ticket string)*websocket.Conn{
  t.Helper();header:=http.Header{"Authorization":[]string{"Bearer "+ticket}}
  conn,resp,err:=websocket.DefaultDialer.Dial(wsURL,header)
  if err!=nil{if resp!=nil{t.Fatalf("dial websocket: %v (HTTP %d)",err,resp.StatusCode)};t.Fatalf("dial websocket: %v",err)}
  return conn
 }
 a:=dial("ticket-a");defer a.Close()
 if e:=readPresence(t,a);e.Type!="presence.joined"{t.Fatalf("expected initial presence, got %+v",e)}
 if e:=readPresence(t,a);e.Type!="room.audio.state"||e.Revision!=1{t.Fatalf("missing initial room audio state: %+v",e)}
 b:=dial("ticket-b");defer b.Close()
 _=readPresence(t,b) // existing client A
 _=readPresence(t,b) // B joined
 if e:=readPresence(t,b);e.Type!="room.audio.state"||e.Revision!=1{t.Fatalf("joining client missed room audio state: %+v",e)}
 _=readPresence(t,a) // B joined
 update:=map[string]any{"protocol_version":1,"type":"room.audio.set","expected_revision":1,"audio_url":"https://media.example.test/room.mp3","playing":true,"seek_ms":125000,"volume":0.7}
 if err:=a.WriteJSON(update);err!=nil{t.Fatalf("send room audio update: %v",err)}
 for label,conn:=range map[string]*websocket.Conn{"client-a":a,"client-b":b}{
  e:=readPresence(t,conn)
  if e.Type!="room.audio.state"||e.Revision!=2{t.Fatalf("%s did not receive committed audio state: %+v",label,e)}
 }
}
