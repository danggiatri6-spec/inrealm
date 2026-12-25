package terrain

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

func(h Handler)registerLayerUpdateRoute(mux *http.ServeMux,auth identity.Authenticator){
	mux.Handle("PATCH /api/v1/worlds/{worldID}/terrain/layers/{layerID}",auth.Middleware(http.HandlerFunc(h.updateLayer)))
}

func(h Handler)updateLayer(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","private, no-store");w.Header().Set("Vary","Authorization")
	store,ok:=h.Store.(LayerUpdateStore)
	if !ok{writeError(w,http.StatusNotImplemented,"terrain_layer_updates_unavailable","terrain layer update storage is not configured");return}
	worldID,layerID,valid:=parseLayerPath(r)
	if !valid||layerID==""{writeError(w,http.StatusBadRequest,"invalid_layer_path","worldID and layerID must be UUIDs");return}
	r.Body=http.MaxBytesReader(w,r.Body,1<<20);decoder:=json.NewDecoder(r.Body);decoder.DisallowUnknownFields()
	var input UpdateLayerInput
	if err:=decoder.Decode(&input);err!=nil{writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return}
	var extra any;if err:=decoder.Decode(&extra);err!=io.EOF{writeError(w,http.StatusBadRequest,"invalid_json","request must contain exactly one JSON value");return}
	if input.ExpectedVersion==0||input.ExpectedVersion>uint64(1)<<63-1{writeError(w,http.StatusBadRequest,"invalid_layer","expected_version must be a positive signed 64-bit integer");return}
	if err:=ValidateCreateLayerInput(CreateLayerInput{Name:input.Name,ReferenceElevationM:input.ReferenceElevationM,
		MinHeightOffsetM:input.MinHeightOffsetM,MaxHeightOffsetM:input.MaxHeightOffsetM});err!=nil{
		writeError(w,http.StatusBadRequest,"invalid_layer",err.Error());return
	}
	principal,_:=identity.FromContext(r.Context())
	item,err:=store.UpdateLayer(r.Context(),principal.UserID,worldID,layerID,input)
	switch{
	case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","terrain layer not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","terrain layer edit access denied")
	case errors.Is(err,ErrVersionConflict):writeError(w,http.StatusConflict,"terrain_layer_version_conflict","terrain layer changed; reload it before editing")
	case errors.Is(err,ErrLayerRangeConflict):writeError(w,http.StatusConflict,"terrain_layer_range_conflict","new height range would exclude existing terrain samples")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not update terrain layer")
	default:writeJSON(w,http.StatusOK,item)
	}
}
