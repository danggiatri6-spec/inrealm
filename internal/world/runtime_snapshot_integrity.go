package world

import "encoding/json"

// runtimeSnapshotIntegrity verifies both the stored format metadata and the
// identity/high-water mark embedded in the immutable snapshot payload. A valid
// checksum alone does not make an unsupported or misbound checkpoint usable.
func runtimeSnapshotIntegrity(payload []byte, formatVersion int, instanceID string, throughSequence int64) bool {
	if formatVersion != runtimeSnapshotFormatVersion {
		return false
	}
	var envelope struct {
		FormatVersion    int    `json:"format_version"`
		WorldInstanceID  string `json:"world_instance_id"`
		ThroughSequence  int64  `json:"through_sequence"`
	}
	if err := json.Unmarshal(payload, &envelope); err != nil {
		return false
	}
	return envelope.FormatVersion == runtimeSnapshotFormatVersion &&
		envelope.WorldInstanceID == instanceID &&
		envelope.ThroughSequence == throughSequence
}
