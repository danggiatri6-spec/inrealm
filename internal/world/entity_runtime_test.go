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
