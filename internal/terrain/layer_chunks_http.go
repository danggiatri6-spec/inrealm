package terrain

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

func (h Handler) registerLayerChunkRoutes(mux *http.ServeMux, auth identity.Authenticator) {\n\th.registerLayerChunkBatchRoute(mux, auth)
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/chunks/{chunkX}/{chunkY}", auth.Middleware(http.HandlerFunc(h.getLayerChunk)))
	mux.Handle("PUT /api/v1/worlds/{worldID}/terrain/layers/{layerID}/chunks/{chunkX}/{chunkY}", auth.Middleware(http.HandlerFunc(h.putLayerChunk)))
	h.registerWaterBodyRoutes(mux, auth)
}

func (h Handler) layerChunkStore(w http.ResponseWriter) (LayerChunkStore, bool) {
	store, ok := h.Store.(LayerChunkStore)
	if !ok { writeError(w,http.StatusNotImplemented,"terrain_layer_chunks_unavailable","layer-aware terrain chunk storage is not configured") }
	return store,ok
}

func (h Handler) getLayerChunk(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","private, no-store")
	w.Header().Set("Vary","Authorization")
	store,ok:=h.layerChunkStore(w);if !ok{return}
	worldID,layerID,valid:=parseLayerPath(r)
	chunkX,chunkY,coordsValid:=validateLayerChunkPath(r.PathValue("chunkX"),r.PathValue("chunkY"))
	if !valid||!coordsValid {writeError(w,http.StatusBadRequest,"invalid_layer_chunk_path","worldID and layerID must be UUIDs and chunk coordinates must be 32-bit integers");return}
	principal,_:=identity.FromContext(r.Context())
	item,err:=store.GetLayerChunk(r.Context(),principal.UserID,worldID,layerID,chunkX,chunkY)
	switch {
	case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","terrain layer chunk not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","terrain layer chunk access denied")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not load terrain layer chunk")
	default:writeJSON(w,http.StatusOK,item)
	}
}

func (h Handler) putLayerChunk(w http.ResponseWriter,r *http.Request) {
	w.Header().Set("Cache-Control","private, no-store")
	w.Header().Set("Vary","Authorization")
	store,ok:=h.layerChunkStore(w);if !ok{return}
	worldID,layerID,valid:=parseLayerPath(r)
	chunkX,chunkY,coordsValid:=validateLayerChunkPath(r.PathValue("chunkX"),r.PathValue("chunkY"))
	if !valid||!coordsValid {writeError(w,http.StatusBadRequest,"invalid_layer_chunk_path","worldID and layerID must be UUIDs and chunk coordinates must be 32-bit integers");return}
	r.Body=http.MaxBytesReader(w,r.Body,1<<20)
	decoder:=json.NewDecoder(r.Body);decoder.DisallowUnknownFields()
	var input PutLayerChunkInput
	if err:=decoder.Decode(&input);err!=nil {writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return}
	var extra any
	if err:=decoder.Decode(&extra);err!=io.EOF {writeError(w,http.StatusBadRequest,"invalid_json","request must contain exactly one JSON value");return}
	if input.ExpectedVersion>uint64(1)<<63-1 {writeError(w,http.StatusBadRequest,"invalid_terrain_chunk","expected_version must fit a signed 64-bit integer");return}
	probe:=Layer{ID:layerID,WorldID:worldID,MinHeightOffsetM:-math.MaxFloat64,MaxHeightOffsetM:math.MaxFloat64}
	if err:=ValidateLayerChunk(LayerChunk{WorldID:worldID,LayerID:layerID,ChunkX:chunkX,ChunkY:chunkY,
		SamplesPerSide:input.SamplesPerSide,ChunkWorldSize:input.ChunkWorldSize,
		SampleSpacing:input.SampleSpacing,HeightOffsets:input.HeightOffsets},probe);err!=nil {
		writeError(w,http.StatusBadRequest,"invalid_terrain_chunk",err.Error());return
	}
	principal,_:=identity.FromContext(r.Context())
	item,err:=store.PutLayerChunk(r.Context(),principal.UserID,worldID,layerID,chunkX,chunkY,input)
	switch {
	case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","terrain layer not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","terrain layer edit access denied")
	case errors.Is(err,ErrVersionConflict):writeError(w,http.StatusConflict,"terrain_version_conflict","terrain layer chunk changed; reload it before editing")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not save terrain layer chunk")
	default:writeJSON(w,http.StatusOK,item)
	}
}
