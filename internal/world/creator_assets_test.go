package world

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestValidateCreatorAssetPayload(t *testing.T) {
	glb := make([]byte, 20)
	copy(glb[:4], "glTF")
	binary.LittleEndian.PutUint32(glb[4:8], 2)
	binary.LittleEndian.PutUint32(glb[8:12], uint32(len(glb)))
	tests := []struct {
		name string
		media string
		prefix []byte
		size int64
		wantErr bool
	}{
		{"valid GLB v2", "model/gltf-binary", glb[:16], int64(len(glb)), false},
		{"invalid GLB magic", "model/gltf-binary", []byte("not-glb-filedata"), 20, true},
		{"GLB declared length mismatch", "model/gltf-binary", func() []byte { b:=bytes.Clone(glb[:16]); binary.LittleEndian.PutUint32(b[8:12],99); return b }(), 20, true},
		{"valid PNG signature", "image/png", []byte{137,80,78,71,13,10,26,10}, 100, false},
		{"invalid PNG signature", "image/png", []byte("not-a-png"), 100, true},
		{"valid Ogg", "audio/ogg", []byte("OggSdata"), 100, false},
		{"unsupported MIME", "application/x-executable", []byte("MZ..."), 100, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := validateCreatorAssetPayload(tt.media, tt.prefix, tt.size)
			if (err != nil) != tt.wantErr { t.Fatalf("error=%v wantErr=%v", err, tt.wantErr) }
		})
	}
}
