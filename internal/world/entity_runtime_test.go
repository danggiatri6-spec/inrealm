package world

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestParseEntityDeleteBaseRevision(t *testing.T) {
	tests := []struct {
		name string
		target string
		body string
		want int64
		wantErr bool
	}{
		{name: "query revision", target: "/delete?base_revision=7", want: 7},
		{name: "legacy JSON body", target: "/delete", body: `{"base_revision":9}`, want: 9},
		{name: "reject zero query", target: "/delete?base_revision=0", wantErr: true},
		{name: "reject nonnumeric query", target: "/delete?base_revision=abc", wantErr: true},
		{name: "reject missing revision", target: "/delete", body: `{}`, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("DELETE", tt.target, strings.NewReader(tt.body))
			recorder := httptest.NewRecorder()
			got, err := parseEntityDeleteBaseRevision(recorder, req)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Fatalf("revision = %d, want %d", got, tt.want)
			}
		})
	}
}


func TestParseEntityEventCursor(t *testing.T) {
	tests := []struct {
		name string
		target string
		wantAfter int64
		wantLimit int
		wantErr bool
	}{
		{name: "defaults", target: "/events", wantAfter: 0, wantLimit: 100},
		{name: "cursor and limit", target: "/events?after=42&limit=250", wantAfter: 42, wantLimit: 250},
		{name: "zero cursor", target: "/events?after=0", wantAfter: 0, wantLimit: 100},
		{name: "negative cursor rejected", target: "/events?after=-1", wantErr: true},
		{name: "invalid cursor rejected", target: "/events?after=abc", wantErr: true},
		{name: "zero limit rejected", target: "/events?limit=0", wantErr: true},
		{name: "oversized limit rejected", target: "/events?limit=501", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", tt.target, nil)
			after, limit, err := parseEntityEventCursor(req)
			if (err != nil) != tt.wantErr {
				t.Fatalf("error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && (after != tt.wantAfter || limit != tt.wantLimit) {
				t.Fatalf("got after=%d limit=%d, want after=%d limit=%d", after, limit, tt.wantAfter, tt.wantLimit)
			}
		})
	}
}
