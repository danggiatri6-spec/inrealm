package world

import "testing"

func TestRuntimeEventRevision(t *testing.T) {
	tests := []struct {
		name    string
		payload string
		want    int64
		wantErr bool
	}{
		{name: "empty payload", payload: "", want: 0},
		{name: "generic revision", payload: `{"revision":7,"resource_version":8}`, want: 7},
		{name: "layer resource version", payload: `{"resource_version":12}`, want: 12},
		{name: "legacy terrain version", payload: `{"terrain_version":9}`, want: 9},
		{name: "resource version takes precedence over legacy terrain", payload: `{"resource_version":12,"terrain_version":9}`, want: 12},
		{name: "zero version", payload: `{"resource_version":0,"terrain_version":0}`, want: 0},
		{name: "malformed payload", payload: `{"resource_version":`, wantErr: true},
		{name: "version outside signed range", payload: `{"resource_version":18446744073709551615}`, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := runtimeEventRevision([]byte(tt.payload))
			if (err != nil) != tt.wantErr {
				t.Fatalf("runtimeEventRevision() error = %v, wantErr %v", err, tt.wantErr)
			}
			if err == nil && got != tt.want {
				t.Fatalf("runtimeEventRevision() = %d, want %d", got, tt.want)
			}
		})
	}
}
