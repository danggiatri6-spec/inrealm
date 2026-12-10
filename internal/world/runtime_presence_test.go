package world

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type testTicketStore struct { tickets map[string]PresencePrincipal }
func (s *testTicketStore) EnterWorld(context.Context,string,string,EnterWorldInput)(EnterWorldResult,error){ return EnterWorldResult{},nil }
func (s *testTicketStore) ConsumeWorldSessionTicket(_ context.Context, ticket, expectedInstanceID string)(PresencePrincipal,error){
	p,ok:=s.tickets[ticket]; if !ok || p.WorldInstanceID != expectedInstanceID { return PresencePrincipal{},ErrRuntimeTicket }; delete(s.tickets,ticket); return p,nil
}
func (s *testTicketStore) RenewWorldSession(context.Context, PresencePrincipal) error { return nil }
func (s *testTicketStore) LeaveWorldSession(context.Context, string, string) error { return nil }




func readPresence(t *testing.T, conn *websocket.Conn) PresenceEvent {
	t.Helper()
	_ = conn.SetReadDeadline(time.Now().Add(2*time.Second))
	var event PresenceEvent
	if err:=conn.ReadJSON(&event); err!=nil { t.Fatalf("read presence event: %v",err) }
	return event
}

func TestTwoClientsShareWorldPresence(t *testing.T) {
	store:=&testTicketStore{tickets:map[string]PresencePrincipal{
		"ticket-a":{WorldInstanceID:"11111111-1111-4111-8111-111111111111",SessionID:"session-a",UserID:"user-a"},
		"ticket-b":{WorldInstanceID:"11111111-1111-4111-8111-111111111111",SessionID:"session-b",UserID:"user-b"},
	}}
	handler:=RuntimeHandler{Store:store,Hub:NewPresenceHub()}
	mux:=http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime",handler.realtime)
	server:=httptest.NewServer(mux); defer server.Close()
	wsURL:="ws"+strings.TrimPrefix(server.URL,"http")+"/api/v1/instances/11111111-1111-4111-8111-111111111111/realtime"
	dial:=func(ticket string)*websocket.Conn{
		t.Helper()
		header:=http.Header{"Authorization":[]string{"Bearer "+ticket}}
		conn,resp,err:=websocket.DefaultDialer.Dial(wsURL,header)
		if err!=nil{if resp!=nil{t.Fatalf("dial websocket: %v (HTTP %d)",err,resp.StatusCode)};t.Fatalf("dial websocket: %v",err)}
		return conn
	}
	a:=dial("ticket-a");defer a.Close()
	if event:=readPresence(t,a);event.Type!="presence.joined"||event.UserID!="user-a"{t.Fatalf("unexpected first join event: %+v",event)}
	b:=dial("ticket-b");defer b.Close()
	if event:=readPresence(t,b);event.Type!="presence.joined"||event.UserID!="user-a"{t.Fatalf("second client did not receive existing member: %+v",event)}
	if event:=readPresence(t,b);event.Type!="presence.joined"||event.UserID!="user-b"{t.Fatalf("second client did not receive own join: %+v",event)}
	if event:=readPresence(t,a);event.Type!="presence.joined"||event.UserID!="user-b"{t.Fatalf("first client did not receive second join: %+v",event)}
}

func TestWebSocketTicketIsSingleUse(t *testing.T) {
	store:=&testTicketStore{tickets:map[string]PresencePrincipal{"one-time":{WorldInstanceID:"11111111-1111-4111-8111-111111111111",SessionID:"s",UserID:"u"}}}
	if _,err:=store.ConsumeWorldSessionTicket(context.Background(),"one-time","11111111-1111-4111-8111-111111111111");err!=nil{t.Fatal(err)}
	if _,err:=store.ConsumeWorldSessionTicket(context.Background(),"one-time","11111111-1111-4111-8111-111111111111");err==nil{t.Fatal("expected consumed ticket to be rejected")}
}

func TestTwoClientsReceiveEntityEditBroadcast(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID:instanceID, SessionID:"session-a", UserID:"user-a"},
		"ticket-b": {WorldInstanceID:instanceID, SessionID:"session-b", UserID:"user-b"},
	}}
	hub := NewPresenceHub()
	handler := RuntimeHandler{Store:store, Hub:hub}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL,"http") + "/api/v1/instances/" + instanceID + "/realtime"
	dial := func(ticket string) *websocket.Conn {
		t.Helper()
		header := http.Header{"Authorization":[]string{"Bearer "+ticket}}
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL,header)
		if err != nil { if resp != nil { t.Fatalf("dial websocket: %v (HTTP %d)",err,resp.StatusCode) }; t.Fatalf("dial websocket: %v",err) }
		return conn
	}
	a := dial("ticket-a")
	defer a.Close()
	_ = readPresence(t,a)
	b := dial("ticket-b")
	defer b.Close()
	_ = readPresence(t,b) // existing client A
	_ = readPresence(t,b) // B joined
	_ = readPresence(t,a) // B joined
	payload := json.RawMessage(`{"entity_type":"primitive","transform":{"position":[1,2,3]}}`)
	hub.publish(PresenceEvent{ProtocolVersion:runtimeProtocolVersion,Type:"entity.updated",WorldInstanceID:instanceID,UserID:"user-a",Sequence:7,EntityID:"entity-1",Revision:2,Payload:payload,At:time.Now().UTC()})
	for name, conn := range map[string]*websocket.Conn{"client-a":a,"client-b":b} {
		event := readPresence(t,conn)
		if event.Type != "entity.updated" || event.EntityID != "entity-1" || event.Revision != 2 || event.Sequence != 7 {
			t.Fatalf("%s did not receive entity update: %+v",name,event)
		}
		if string(event.Payload) != string(payload) { t.Fatalf("%s received wrong entity payload: %s",name,event.Payload) }
	}
}


func TestAvatarStateBroadcastValidationAndJoinSnapshot(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"},
		"ticket-b": {WorldInstanceID: instanceID, SessionID: "session-b", UserID: "user-b"},
	}}
	hub := NewPresenceHub()
	handler := RuntimeHandler{Store: store, Hub: hub}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/instances/" + instanceID + "/realtime"
	dial := func(ticket string) *websocket.Conn {
		t.Helper()
		header := http.Header{"Authorization": []string{"Bearer " + ticket}}
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
		if err != nil {
			if resp != nil { t.Fatalf("dial websocket: %v (HTTP %d)", err, resp.StatusCode) }
			t.Fatalf("dial websocket: %v", err)
		}
		return conn
	}

	a := dial("ticket-a")
	defer a.Close()
	if event := readPresence(t, a); event.Type != "presence.joined" || event.UserID != "user-a" {
		t.Fatalf("unexpected first join event: %+v", event)
	}
	initial := map[string]any{
		"protocol_version": runtimeProtocolVersion, "type": "avatar.state", "sequence": 1,
		"position": []float64{0, 0, 0}, "rotation": []float64{0, 0, 0, 1},
		"motion_state": "idle", "grounded": true, "user_id": "spoofed-user",
	}
	if err := a.WriteJSON(initial); err != nil { t.Fatalf("send initial avatar state: %v", err) }
	firstState := readPresence(t, a)
	if firstState.Type != "avatar.state" || firstState.UserID != "user-a" || firstState.SessionID != "session-a" || firstState.Sequence != 1 {
		t.Fatalf("server did not bind avatar state to authenticated ticket identity: %+v", firstState)
	}

	b := dial("ticket-b")
	defer b.Close()
	if event := readPresence(t, b); event.Type != "presence.joined" || event.UserID != "user-a" {
		t.Fatalf("joining client did not receive existing presence: %+v", event)
	}
	if event := readPresence(t, b); event.Type != "avatar.state" || event.UserID != "user-a" {
		t.Fatalf("joining client did not receive existing avatar snapshot: %+v", event)
	}
	if event := readPresence(t, b); event.Type != "presence.joined" || event.UserID != "user-b" {
		t.Fatalf("joining client did not receive its own presence: %+v", event)
	}
	if event := readPresence(t, a); event.Type != "presence.joined" || event.UserID != "user-b" {
		t.Fatalf("existing client did not receive new presence: %+v", event)
	}

	// A teleport-sized update is rejected without consuming its sequence number.
	teleport := map[string]any{
		"protocol_version": runtimeProtocolVersion, "type": "avatar.state", "sequence": 2,
		"position": []float64{5000, 0, 0}, "rotation": []float64{0, 0, 0, 1},
		"motion_state": "run", "grounded": true,
	}
	if err := a.WriteJSON(teleport); err != nil { t.Fatalf("send invalid teleport: %v", err) }
	time.Sleep(60 * time.Millisecond)
	validMove := map[string]any{
		"protocol_version": runtimeProtocolVersion, "type": "avatar.state", "sequence": 2,
		"position": []float64{0.5, 0, 0}, "rotation": []float64{0, 0, 0, 1},
		"motion_state": "walk", "grounded": true,
	}
	if err := a.WriteJSON(validMove); err != nil { t.Fatalf("send valid movement: %v", err) }
	for name, conn := range map[string]*websocket.Conn{"client-a": a, "client-b": b} {
		event := readPresence(t, conn)
		if event.Type != "avatar.state" || event.UserID != "user-a" || event.SessionID != "session-a" || event.Sequence != 2 {
			t.Fatalf("%s did not receive validated movement state: %+v", name, event)
		}
		var payload struct {
			Position []float64 `json:"position"`
			MotionState string `json:"motion_state"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil { t.Fatalf("%s received invalid state payload: %v", name, err) }
		if len(payload.Position) != 3 || payload.Position[0] != 0.5 || payload.MotionState != "walk" {
			t.Fatalf("%s received unexpected movement payload: %+v", name, payload)
		}
	}
 
	// Flight is a supported Viewer locomotion state and must be replicated too.
	time.Sleep(60 * time.Millisecond)
	flight := map[string]any{
		"protocol_version": runtimeProtocolVersion, "type": "avatar.state", "sequence": 3,
		"position": []float64{0.7, 0, 0.2}, "rotation": []float64{0, 0, 0, 1},
		"motion_state": "fly", "grounded": false,
	}
	if err := a.WriteJSON(flight); err != nil { t.Fatalf("send flight state: %v", err) }
	for name, conn := range map[string]*websocket.Conn{"client-a": a, "client-b": b} {
		event := readPresence(t, conn)
		if event.Type != "avatar.state" || event.SessionID != "session-a" || event.Sequence != 3 {
			t.Fatalf("%s did not receive flight state: %+v", name, event)
		}
		var payload struct {
			MotionState string `json:"motion_state"`
			Grounded bool `json:"grounded"`
		}
		if err := json.Unmarshal(event.Payload, &payload); err != nil { t.Fatalf("%s received invalid flight payload: %v", name, err) }
		if payload.MotionState != "fly" || payload.Grounded {
			t.Fatalf("%s received incorrect flight state: %+v", name, payload)
		}
	}

}


func TestRealtimeHeartbeatRenewsSessionLease(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"},
	}}
	handler := RuntimeHandler{Store: store, Hub: NewPresenceHub()}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/instances/" + instanceID + "/realtime"
	header := http.Header{"Authorization": []string{"Bearer ticket-a"}}
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		if resp != nil { t.Fatalf("dial websocket: %v (HTTP %d)", err, resp.StatusCode) }
		t.Fatalf("dial websocket: %v", err)
	}
	defer conn.Close()
	_ = readPresence(t, conn)
	if err := conn.WriteJSON(map[string]any{"protocol_version": runtimeProtocolVersion, "type": "session.heartbeat"}); err != nil {
		t.Fatalf("send session heartbeat: %v", err)
	}
	ack := readPresence(t, conn)
	if ack.Type != "session.heartbeat.ack" || ack.SessionID != "session-a" || ack.UserID != "user-a" {
		t.Fatalf("unexpected session heartbeat acknowledgement: %+v", ack)
	}
}

func TestWrongInstanceDoesNotConsumeWebSocketTicket(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	wrongInstanceID := "22222222-2222-4222-8222-222222222222"
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"bound-ticket": {WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"},
	}}
	if _, err := store.ConsumeWorldSessionTicket(context.Background(), "bound-ticket", wrongInstanceID); err == nil {
		t.Fatal("ticket must not authorize a different world instance")
	}
	if _, ok := store.tickets["bound-ticket"]; !ok {
		t.Fatal("wrong-instance request consumed a valid ticket")
	}
	principal, err := store.ConsumeWorldSessionTicket(context.Background(), "bound-ticket", instanceID)
	if err != nil { t.Fatalf("ticket should remain usable for its bound instance: %v", err) }
	if principal.WorldInstanceID != instanceID { t.Fatalf("ticket resolved to unexpected instance: %+v", principal) }
}

type fakeRoomAudioStore struct {
 mu sync.Mutex
 ownerID string
 state RoomAudioState
 sequence int64
}
func (s *fakeRoomAudioStore) GetRoomAudioState(context.Context,string,string)(RoomAudioState,error) {
 s.mu.Lock(); defer s.mu.Unlock(); return s.state,nil
}
func (s *fakeRoomAudioStore) SetRoomAudioState(_ context.Context,userID,_ string,in RoomAudioInput)(RoomAudioMutation,error) {
 s.mu.Lock(); defer s.mu.Unlock()
 if userID!=s.ownerID{return RoomAudioMutation{},ErrRoomAudioForbidden}
 if in.ExpectedRevision!=s.state.Revision{return RoomAudioMutation{},ErrRoomAudioRevision}
 if err:=validateRoomAudioInput(in);err!=nil{return RoomAudioMutation{},err}
 s.state.AudioURL=in.AudioURL;s.state.Playing=in.Playing;s.state.SeekMS=in.SeekMS;s.state.Volume=in.Volume
 s.state.Revision++;s.state.UpdatedByUserID=userID;s.state.UpdatedAt=time.Now().UTC();s.sequence++
 return RoomAudioMutation{State:s.state,Sequence:s.sequence},nil
}

func TestRoomAudioStateSnapshotAndBroadcast(t *testing.T) {
 instanceID:="11111111-1111-4111-8111-111111111111"
 tickets:=&testTicketStore{tickets:map[string]PresencePrincipal{
  "ticket-a":{WorldInstanceID:instanceID,SessionID:"session-a",UserID:"user-a"},
  "ticket-b":{WorldInstanceID:instanceID,SessionID:"session-b",UserID:"user-b"},
 }}
 audio:=&fakeRoomAudioStore{ownerID:"user-a",state:RoomAudioState{AudioURL:"",Playing:false,SeekMS:0,Volume:0.7,Revision:1,UpdatedAt:time.Now().UTC()}}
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
 if e:=readPresence(t,a);e.Type!="presence.joined"{t.Fatalf("expected own join, got %+v",e)}
 if e:=readPresence(t,a);e.Type!="room.audio.state"||e.Revision!=1{t.Fatalf("expected initial room audio snapshot, got %+v",e)}
 b:=dial("ticket-b");defer b.Close()
 if e:=readPresence(t,b);e.Type!="presence.joined"||e.UserID!="user-a"{t.Fatalf("expected existing member snapshot, got %+v",e)}
 if e:=readPresence(t,b);e.Type!="presence.joined"||e.UserID!="user-b"{t.Fatalf("expected second client join, got %+v",e)}
 if e:=readPresence(t,b);e.Type!="room.audio.state"||e.Revision!=1{t.Fatalf("expected second client audio snapshot, got %+v",e)}
 if e:=readPresence(t,a);e.Type!="presence.joined"||e.UserID!="user-b"{t.Fatalf("expected first client to see second join, got %+v",e)}
 command:=map[string]any{"protocol_version":runtimeProtocolVersion,"type":"room.audio.set","expected_revision":1,"audio_url":"https://media.example.test/room.mp3","playing":true,"seek_ms":2500,"volume":0.55}
 if err:=a.WriteJSON(command);err!=nil{t.Fatalf("send room audio command: %v",err)}
 for name,conn:=range map[string]*websocket.Conn{"owner":a,"resident":b}{
  e:=readPresence(t,conn)
  if e.Type!="room.audio.state"||e.Revision!=2||e.Sequence!=1{t.Fatalf("%s did not receive room audio update: %+v",name,e)}
  var state RoomAudioState
  if err:=json.Unmarshal(e.Payload,&state);err!=nil{t.Fatalf("decode audio state: %v",err)}
  if state.AudioURL!="https://media.example.test/room.mp3"||!state.Playing||state.SeekMS!=2500||state.Volume!=0.55{t.Fatalf("%s received wrong audio state: %+v",name,state)}
 }
}

func TestPresenceHubDisconnectSessionBroadcastsLeave(t *testing.T) {
 instanceID:="11111111-1111-4111-8111-111111111111"
 store:=&testTicketStore{tickets:map[string]PresencePrincipal{
  "ticket-a":{WorldInstanceID:instanceID,SessionID:"session-a",UserID:"user-a"},
  "ticket-b":{WorldInstanceID:instanceID,SessionID:"session-b",UserID:"user-b"},
 }}
 hub:=NewPresenceHub()
 handler:=RuntimeHandler{Store:store,Hub:hub}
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
 if e:=readPresence(t,a);e.Type!="presence.joined"{t.Fatalf("expected client A join, got %+v",e)}
 b:=dial("ticket-b");defer b.Close()
 _=readPresence(t,b) // existing A
 if e:=readPresence(t,b);e.Type!="presence.joined"||e.UserID!="user-b"{t.Fatalf("expected client B join, got %+v",e)}
 if e:=readPresence(t,a);e.Type!="presence.joined"||e.UserID!="user-b"{t.Fatalf("client A missed B join: %+v",e)}
 hub.disconnectSession("session-b")
 if e:=readPresence(t,a);e.Type!="presence.left"||e.UserID!="user-b"{t.Fatalf("client A did not receive presence.left after session disconnect: %+v",e)}
}


func TestTwoClientsReceiveTerrainChunkUpdateBroadcast(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"},
		"ticket-b": {WorldInstanceID: instanceID, SessionID: "session-b", UserID: "user-b"},
	}}
	hub := NewPresenceHub()
	handler := RuntimeHandler{Store: store, Hub: hub}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/instances/" + instanceID + "/realtime"
	dial := func(ticket string) *websocket.Conn {
		t.Helper()
		header := http.Header{"Authorization": []string{"Bearer " + ticket}}
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
		if err != nil {
			if resp != nil { t.Fatalf("dial websocket: %v (HTTP %d)", err, resp.StatusCode) }
			t.Fatalf("dial websocket: %v", err)
		}
		return conn
	}

	a := dial("ticket-a")
	defer a.Close()
	_ = readPresence(t, a)
	b := dial("ticket-b")
	defer b.Close()
	_ = readPresence(t, b) // existing member A
	_ = readPresence(t, b) // B joined
	_ = readPresence(t, a) // B joined

	payload, err := json.Marshal(terrainChunkUpdatedPayload{
		WorldID: "22222222-2222-4222-8222-222222222222",
		ChunkX: -1, ChunkY: 3, TerrainVersion: 9,
		SamplesPerSide: 65, ChunkWorldSize: 64, SampleSpacing: 1,
		FetchRequired: true,
	})
	if err != nil { t.Fatalf("marshal terrain update: %v", err) }
	hub.publish(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion,
		Type: "terrain.chunk.updated",
		WorldInstanceID: instanceID,
		Sequence: 12,
		Revision: 9,
		Payload: payload,
		At: time.Now().UTC(),
	})
	for name, conn := range map[string]*websocket.Conn{"client-a": a, "client-b": b} {
		event := readPresence(t, conn)
		if event.Type != "terrain.chunk.updated" || event.Sequence != 12 || event.Revision != 9 {
			t.Fatalf("%s did not receive terrain update event: %+v", name, event)
		}
		var decoded terrainChunkUpdatedPayload
		if err := json.Unmarshal(event.Payload, &decoded); err != nil { t.Fatalf("%s received invalid terrain payload: %v", name, err) }
		if decoded.ChunkX != -1 || decoded.ChunkY != 3 || decoded.TerrainVersion != 9 || !decoded.FetchRequired {
			t.Fatalf("%s received unexpected terrain payload: %+v", name, decoded)
		}
	}
}

func TestRemotePresenceSnapshotCannotResurrectAfterLeave(t *testing.T) {
	hub := NewPresenceHub()
	instanceID := "11111111-1111-4111-8111-111111111111"
	sessionID := "22222222-2222-4222-8222-222222222222"
	userID := "33333333-3333-4333-8333-333333333333"
	joinedAt := time.Now().UTC()
	leftAt := joinedAt.Add(2 * time.Second)

	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.joined",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID, At: joinedAt,
	})
	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.left",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID, At: leftAt,
	})
	// A delayed snapshot response captured before the leave must not recreate
	// the remote member or its avatar after the newer leave tombstone.
	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.joined",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID, At: joinedAt.Add(time.Second),
	})
	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID,
		Sequence: 9, At: joinedAt.Add(time.Second),
		Payload: []byte(`{"position":[0,0,0]}`),
	})

	hub.mu.Lock()
	defer hub.mu.Unlock()
	presence := hub.presenceEvents[instanceID][sessionID]
	if presence.Type != "presence.left" || !presence.At.Equal(leftAt) {
		t.Fatalf("stale snapshot overwrote newer leave tombstone: %+v", presence)
	}
	if _, ok := hub.avatarStates[instanceID][sessionID]; ok {
		t.Fatal("stale avatar snapshot resurrected a departed session")
	}
}

func TestPresenceHubSnapshotContainsOnlyLocalMembersAndLatestAvatars(t *testing.T) {
	hub := NewPresenceHub()
	instanceID := "11111111-1111-4111-8111-111111111111"
	principal := PresencePrincipal{WorldInstanceID: instanceID, SessionID: "session-local", UserID: "user-local"}
	joinedAt := time.Now().UTC()
	avatar := PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state",
		WorldInstanceID: instanceID, SessionID: principal.SessionID, UserID: principal.UserID,
		Sequence: 4, At: joinedAt.Add(time.Second), Payload: []byte(`{"position":[1,2,3]}`),
	}
	// Seed the hub directly: this test inspects snapshot serialization, not
	// WebSocket writes, so no live network connection is required.
	hub.mu.Lock()
	hub.instances[instanceID] = map[string]*presenceClient{
		principal.SessionID: {principal: principal, joinedAt: joinedAt},
	}
	hub.avatarStates[instanceID] = map[string]PresenceEvent{principal.SessionID: avatar}
	hub.mu.Unlock()

	events := hub.localSnapshotEvents(instanceID)
	if len(events) != 2 {
		t.Fatalf("expected one local presence and one avatar state, got %d events: %+v", len(events), events)
	}
	if events[0].Type != "presence.joined" || events[0].SessionID != principal.SessionID || !events[0].At.Equal(joinedAt) {
		t.Fatalf("unexpected local presence snapshot: %+v", events[0])
	}
	if events[1].Type != "avatar.state" || events[1].Sequence != avatar.Sequence {
		t.Fatalf("unexpected local avatar snapshot: %+v", events[1])
	}
}

func TestRemotePresenceHeartbeatRenewsAndExpiresLease(t *testing.T) {
	hub := NewPresenceHub()
	instanceID := "11111111-1111-4111-8111-111111111111"
	sessionID := "22222222-2222-4222-8222-222222222222"
	userID := "33333333-3333-4333-8333-333333333333"
	now := time.Now().UTC()
	joinedAt := now.Add(-2 * remotePresenceLease)
	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.joined",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID, At: joinedAt,
	})
	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID,
		Sequence: 1, At: joinedAt, Payload: []byte(`{"position":[0,0,0]}`),
	})
	heartbeatAt := now.Add(-10 * time.Second)
	hub.publishRemoteTransient(PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion, Type: "presence.heartbeat",
		WorldInstanceID: instanceID, SessionID: sessionID, UserID: userID, At: heartbeatAt,
	})
	hub.expireRemotePresence(now)

	hub.mu.Lock()
	presence, exists := hub.presenceEvents[instanceID][sessionID]
	_, hasAvatar := hub.avatarStates[instanceID][sessionID]
	hub.mu.Unlock()
	if !exists || presence.Type != "presence.joined" || !presence.At.Equal(heartbeatAt) || !hasAvatar {
		t.Fatalf("valid remote heartbeat did not renew presence lease: presence=%+v exists=%v avatar=%v", presence, exists, hasAvatar)
	}

	expiryTime := heartbeatAt.Add(remotePresenceLease + time.Second)
	hub.expireRemotePresence(expiryTime)
	hub.mu.Lock()
	presence, exists = hub.presenceEvents[instanceID][sessionID]
	_, hasAvatar = hub.avatarStates[instanceID][sessionID]
	hub.mu.Unlock()
	if !exists || presence.Type != "presence.left" || hasAvatar {
		t.Fatalf("stale remote presence was not expired: presence=%+v exists=%v avatar=%v", presence, exists, hasAvatar)
	}
}


func TestTwoClientsObserveSessionReconnect(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	principalA := PresencePrincipal{WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"}
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"},
		"ticket-b": {WorldInstanceID: instanceID, SessionID: "session-b", UserID: "user-b"},
		"ticket-a-reconnect": principalA,
	}}
	hub := NewPresenceHub()
	handler := RuntimeHandler{Store: store, Hub: hub}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()
	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/instances/" + instanceID + "/realtime"
	dial := func(ticket string) *websocket.Conn {
		t.Helper()
		header := http.Header{"Authorization": []string{"Bearer " + ticket}}
		conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
		if err != nil {
			if resp != nil { t.Fatalf("dial websocket: %v (HTTP %d)", err, resp.StatusCode) }
			t.Fatalf("dial websocket: %v", err)
		}
		return conn
	}

	a := dial("ticket-a")
	if e := readPresence(t, a); e.Type != "presence.joined" || e.UserID != "user-a" {
		t.Fatalf("initial A join missing: %+v", e)
	}
	b := dial("ticket-b")
	defer b.Close()
	_ = readPresence(t, b) // existing A
	if e := readPresence(t, b); e.Type != "presence.joined" || e.UserID != "user-b" {
		t.Fatalf("B join missing: %+v", e)
	}
	if e := readPresence(t, a); e.Type != "presence.joined" || e.UserID != "user-b" {
		t.Fatalf("A missed B join: %+v", e)
	}

	// Simulate an ungraceful network disconnect. The surviving client must
	// observe leave before the same authenticated session reconnects.
	_ = a.Close()
	if e := readPresence(t, b); e.Type != "presence.left" || e.SessionID != "session-a" {
		t.Fatalf("B did not observe A disconnect: %+v", e)
	}

	reconnectedA := dial("ticket-a-reconnect")
	defer reconnectedA.Close()
	if e := readPresence(t, reconnectedA); e.Type != "presence.joined" || e.UserID != "user-b" {
		t.Fatalf("reconnected A did not receive current B snapshot: %+v", e)
	}
	if e := readPresence(t, reconnectedA); e.Type != "presence.joined" || e.SessionID != "session-a" {
		t.Fatalf("reconnected A did not receive its own join: %+v", e)
	}
	if e := readPresence(t, b); e.Type != "presence.joined" || e.SessionID != "session-a" {
		t.Fatalf("B did not observe A reconnect: %+v", e)
	}
}

func TestAvatarStateRateLimitCapsAcceptedFramesAtTwentyHertz(t *testing.T) {
	principal := PresencePrincipal{
		WorldInstanceID: "11111111-1111-4111-8111-111111111111",
		SessionID: "22222222-2222-4222-8222-222222222222",
		UserID: "33333333-3333-4333-8333-333333333333",
	}
	base := time.Now().UTC()
	input := AvatarStateInput{
		ProtocolVersion: runtimeProtocolVersion, Type: "avatar.state", Sequence: 1,
		Position: [3]float64{0, 0, 0}, Rotation: [4]float64{0, 0, 0, 1},
		MotionState: "idle", Grounded: true,
	}
	if _, ok := validateAvatarState(input, principal, 0, [3]float64{}, false, time.Time{}, base); !ok {
		t.Fatal("first avatar frame should be accepted")
	}
	input.Sequence = 2
	if _, ok := validateAvatarState(input, principal, 1, [3]float64{}, true, base, base.Add(minAvatarStateInterval-time.Millisecond)); ok {
		t.Fatal("avatar frame inside the 50ms interval should be rate-limited")
	}
	if _, ok := validateAvatarState(input, principal, 1, [3]float64{}, true, base, base.Add(minAvatarStateInterval)); !ok {
		t.Fatal("avatar frame at the 50ms interval should be accepted")
	}
}


func TestDurableTerrainEventUsesDispatcherOnly(t *testing.T) {
	instanceID := "11111111-1111-4111-8111-111111111111"
	store := &testTicketStore{tickets: map[string]PresencePrincipal{
		"ticket-a": {WorldInstanceID: instanceID, SessionID: "session-a", UserID: "user-a"},
	}}
	hub := NewPresenceHub()
	hub.EnableDurableEventDispatch()
	handler := RuntimeHandler{Store: store, Hub: hub}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/v1/instances/{instanceID}/realtime", handler.realtime)
	server := httptest.NewServer(mux)
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http") + "/api/v1/instances/" + instanceID + "/realtime"
	header := http.Header{"Authorization": []string{"Bearer ticket-a"}}
	conn, resp, err := websocket.DefaultDialer.Dial(wsURL, header)
	if err != nil {
		if resp != nil { t.Fatalf("dial websocket: %v (HTTP %d)", err, resp.StatusCode) }
		t.Fatalf("dial websocket: %v", err)
	}
	defer conn.Close()
	if event := readPresence(t, conn); event.Type != "presence.joined" {
		t.Fatalf("expected initial presence join, got %+v", event)
	}

	event := PresenceEvent{
		ProtocolVersion: runtimeProtocolVersion,
		Type: "terrain.layer.deleted",
		WorldInstanceID: instanceID,
		Sequence: 42,
		Revision: 3,
		Payload: json.RawMessage(`{"layer_id":"layer-1","resource_version":3,"fetch_required":true}`),
		At: time.Now().UTC(),
	}
	hub.publish(event)
	_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	var unexpected PresenceEvent
	if err := conn.ReadJSON(&unexpected); err == nil {
		t.Fatalf("request-handler fast path duplicated durable event: %+v", unexpected)
	}

	// The durable dispatcher is the sole publisher for persisted events.
	hub.publishFromDispatcher(event)
	got := readPresence(t, conn)
	if got.Type != event.Type || got.Sequence != event.Sequence || got.WorldInstanceID != instanceID {
		t.Fatalf("dispatcher event mismatch: got %+v want %+v", got, event)
	}

	_ = conn.SetReadDeadline(time.Now().Add(100 * time.Millisecond))
	if err := conn.ReadJSON(&unexpected); err == nil {
		t.Fatalf("durable event was delivered more than once: %+v", unexpected)
	}
}
