package scenedelivery

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type fakeUploadStore struct {
	session UploadSession
	max int64
	createErr error
	claimErr error
	finishErr error
	claimed bool
	finished bool
	size int64
	digest string
}

func (f *fakeUploadStore) CreateUploadSession(_ context.Context, ownerID, worldID string) (UploadSession,error) {
	if f.createErr != nil { return UploadSession{},f.createErr }
	return f.session,nil
}
func (f *fakeUploadStore) ClaimUpload(_ context.Context, ownerID, sessionID string) (int64,error) {
	if f.claimErr != nil { return 0,f.claimErr }
	if f.claimed { return 0,ErrUploadUnavailable }
	f.claimed=true
	return f.max,nil
}
func (f *fakeUploadStore) FinishUpload(_ context.Context, ownerID, sessionID string,size int64,digest string) error {
	if f.finishErr != nil { return f.finishErr }
	f.finished=true; f.size=size; f.digest=digest
	return nil
}
func (f *fakeUploadStore) ResetUpload(context.Context,string,string) error { f.claimed=false; return nil }

func uploadMux(t *testing.T, root string, store UploadStore) *http.ServeMux {
	t.Helper()
	h,err:=NewUploadHandler(root,store)
	if err!=nil { t.Fatal(err) }
	mux:=http.NewServeMux()
	auth:=identity.Authenticator{Resolver: testPrincipalResolver{}}
	h.Register(mux,auth)
	return mux
}

type testPrincipalResolver struct{}
func (testPrincipalResolver) Resolve(*http.Request) (identity.Principal,error) { return identity.Principal{UserID:"aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"},nil }

func TestUploadSessionCreateOwnerOnly(t *testing.T) {
	root:=t.TempDir()
	store:=&fakeUploadStore{session:UploadSession{ID:"bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb",WorldID:"cccccccc-cccc-4ccc-8ccc-cccccccccccc",Status:"created",MaxBytes:MaxUploadBytes,ExpiresAt:time.Now().Add(time.Hour)}}
	mux:=uploadMux(t,root,store)
	req:=httptest.NewRequest(http.MethodPost,"/api/v1/worlds/"+store.session.WorldID+"/scene-upload-sessions",nil)
	rec:=httptest.NewRecorder(); mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusCreated { t.Fatalf("create status=%d body=%s",rec.Code,rec.Body.String()) }
	if !strings.Contains(rec.Body.String(),store.session.ID) { t.Fatalf("session id missing: %s",rec.Body.String()) }
	store.createErr=ErrUploadForbidden
	req=httptest.NewRequest(http.MethodPost,"/api/v1/worlds/"+store.session.WorldID+"/scene-upload-sessions",nil)
	rec=httptest.NewRecorder(); mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusForbidden { t.Fatalf("forbidden create status=%d",rec.Code) }
}

func TestUploadStreamsToQuarantineAndRecordsDigest(t *testing.T) {
	root:=t.TempDir()
	sessionID:="bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	store:=&fakeUploadStore{max:1024}
	mux:=uploadMux(t,root,store)
	payload:=[]byte("opaque-archive-bytes")
	req:=httptest.NewRequest(http.MethodPut,"/api/v1/scene-upload-sessions/"+sessionID+"/content",strings.NewReader(string(payload)))
	rec:=httptest.NewRecorder(); mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusCreated { t.Fatalf("upload status=%d body=%s",rec.Code,rec.Body.String()) }
	stored,err:=os.ReadFile(filepath.Join(root,sessionID+".bundle"))
	if err!=nil { t.Fatal(err) }
	if string(stored)!=string(payload) { t.Fatalf("stored bytes=%q",stored) }
	sum:=sha256.Sum256(payload)
	if !store.finished || store.size!=int64(len(payload)) || store.digest!=hex.EncodeToString(sum[:]) { t.Fatalf("finish record incorrect: %#v",store) }
}

func TestUploadRejectsOversizeAndResetsSession(t *testing.T) {
	root:=t.TempDir()
	sessionID:="bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	store:=&fakeUploadStore{max:4}
	mux:=uploadMux(t,root,store)
	req:=httptest.NewRequest(http.MethodPut,"/api/v1/scene-upload-sessions/"+sessionID+"/content",strings.NewReader("12345"))
	rec:=httptest.NewRecorder(); mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusRequestEntityTooLarge { t.Fatalf("oversize status=%d",rec.Code) }
	if store.finished || store.claimed { t.Fatal("oversize upload was not reset") }
	entries,err:=os.ReadDir(root); if err!=nil { t.Fatal(err) }
	if len(entries)!=0 { t.Fatalf("quarantine should not retain rejected upload: %v",entries) }
}

func TestUploadRejectsDuplicateAndEmptyBodies(t *testing.T) {
	root:=t.TempDir()
	store:=&fakeUploadStore{max:128,claimErr:ErrUploadUnavailable}
	mux:=uploadMux(t,root,store)
	req:=httptest.NewRequest(http.MethodPut,"/api/v1/scene-upload-sessions/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb/content",strings.NewReader("data"))
	rec:=httptest.NewRecorder(); mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusConflict { t.Fatalf("duplicate status=%d",rec.Code) }
	store.claimErr=nil; store.max=128
	req=httptest.NewRequest(http.MethodPut,"/api/v1/scene-upload-sessions/bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb/content",strings.NewReader(""))
	rec=httptest.NewRecorder(); mux.ServeHTTP(rec,req)
	if rec.Code!=http.StatusBadRequest { t.Fatalf("empty status=%d",rec.Code) }
}

func TestNewUploadHandlerRejectsSymlinkRoot(t *testing.T) {
	if os.PathSeparator=='\\' { t.Skip("symlink behavior differs on Windows") }
	realRoot:=t.TempDir(); parent:=t.TempDir(); link:=filepath.Join(parent,"quarantine")
	if err:=os.Symlink(realRoot,link); err!=nil { t.Skipf("symlink unavailable: %v",err) }
	_,err:=NewUploadHandler(link,&fakeUploadStore{})
	if err==nil || errors.Is(err,ErrUploadForbidden) { t.Fatal("symlinked quarantine root unexpectedly accepted") }
}
