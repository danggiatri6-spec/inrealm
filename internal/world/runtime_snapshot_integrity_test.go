package world

import "testing"

func TestRuntimeSnapshotIntegrity(t *testing.T) {
	const instanceID = "00000000-0000-4000-8000-000000000001"
	valid := `{"format_version":2,"world_instance_id":"00000000-0000-4000-8000-000000000001","through_sequence":42}`
	tests := []struct {
		name string
		payload string
		formatVersion int
		instanceID string
		sequence int64
		want bool
	}{
		{name:"valid current snapshot", payload:valid, formatVersion:runtimeSnapshotFormatVersion, instanceID:instanceID, sequence:42, want:true},
		{name:"unsupported stored format", payload:valid, formatVersion:runtimeSnapshotFormatVersion+1, instanceID:instanceID, sequence:42},
		{name:"unsupported payload format", payload:`{"format_version":99,"world_instance_id":"00000000-0000-4000-8000-000000000001","through_sequence":42}`, formatVersion:runtimeSnapshotFormatVersion, instanceID:instanceID, sequence:42},
		{name:"wrong instance", payload:`{"format_version":2,"world_instance_id":"00000000-0000-4000-8000-000000000002","through_sequence":42}`, formatVersion:runtimeSnapshotFormatVersion, instanceID:instanceID, sequence:42},
		{name:"wrong high water mark", payload:valid, formatVersion:runtimeSnapshotFormatVersion, instanceID:instanceID, sequence:41},
		{name:"malformed payload", payload:`{"format_version":2`, formatVersion:runtimeSnapshotFormatVersion, instanceID:instanceID, sequence:42},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := runtimeSnapshotIntegrity([]byte(tt.payload), tt.formatVersion, tt.instanceID, tt.sequence); got != tt.want {
				t.Fatalf("runtimeSnapshotIntegrity() = %v, want %v", got, tt.want)
			}
		})
	}
}
