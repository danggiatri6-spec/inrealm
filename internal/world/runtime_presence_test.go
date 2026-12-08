package world

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

type testTicketStore struct { tickets map[string]PresencePrincipal }
func (s *testTicketStore) EnterWorld(context.Context,string,string,EnterWorldInput)(EnterWorldResult,error){ return EnterWorldResult{},nil }
func (s *testTicketStore) ConsumeWorldSessionTicket(_ context.Context, ticket string)(PresencePrincipal,error){
	p,ok:=s.tickets[ticket]; if !ok { return PresencePrincipal{},ErrRuntimeTicket }; delete(s.tickets,ticket); return p,nil
}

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
	if _,err:=store.ConsumeWorldSessionTicket(context.Background(),"one-time");err!=nil{t.Fatal(err)}
	if _,err:=store.ConsumeWorldSessionTicket(context.Background(),"one-time");err==nil{t.Fatal("expected consumed ticket to be rejected")}
}
