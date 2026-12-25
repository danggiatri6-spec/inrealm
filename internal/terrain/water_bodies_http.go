package terrain

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type deleteWaterBodyInput struct { ExpectedVersion uint64 `json:"expected_version"` }

func(h Handler)registerWaterBodyRoutes(mux *http.ServeMux,auth identity.Authenticator){
	mux.Handle("GET /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies",auth.Middleware(http.HandlerFunc(h.listWaterBodies)))
	mux.Handle("POST /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies",auth.Middleware(http.HandlerFunc(h.createWaterBody)))
	mux.Handle("PATCH /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies/{bodyID}",auth.Middleware(http.HandlerFunc(h.updateWaterBody)))
	mux.Handle("DELETE /api/v1/worlds/{worldID}/terrain/layers/{layerID}/water-bodies/{bodyID}",auth.Middleware(http.HandlerFunc(h.deleteWaterBody)))
}

func(h Handler)waterBodyStore(w http.ResponseWriter)(WaterBodyStore,bool){
	store,ok:=h.Store.(WaterBodyStore)
	if !ok{writeError(w,http.StatusNotImplemented,"water_bodies_unavailable","water body storage is not configured")}
	return store,ok
}

func(h Handler)listWaterBodies(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","private, no-store");w.Header().Set("Vary","Authorization")
	store,ok:=h.waterBodyStore(w);if !ok{return}
	worldID,layerID,valid:=parseLayerPath(r);if !valid{writeError(w,http.StatusBadRequest,"invalid_layer_path","worldID and layerID must be UUIDs");return}
	query := r.URL.Query()
	afterID := query.Get("after")
	if afterID != "" && !worldIDPattern.MatchString(afterID) {
		writeError(w, http.StatusBadRequest, "invalid_cursor", "after must be a water body UUID cursor")
		return
	}
	limit := 50
	if rawLimit := query.Get("limit"); rawLimit != "" {
		parsed, parseErr := strconv.Atoi(rawLimit)
		if parseErr != nil || parsed < 1 || parsed > 100 {
			writeError(w, http.StatusBadRequest, "invalid_limit", "limit must be an integer between 1 and 100")
			return
		}
		limit = parsed
	}
	principal,_:=identity.FromContext(r.Context())
	items,nextCursor,err:=store.ListWaterBodies(r.Context(),principal.UserID,worldID,layerID,afterID,limit)
	switch{case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","terrain layer not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","water body access denied")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not list water bodies")
	default:
		response := map[string]any{"items":items}
		if nextCursor != "" { response["next_cursor"] = nextCursor }
		writeJSON(w,http.StatusOK,response)
	}
}

func(h Handler)createWaterBody(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","private, no-store");w.Header().Set("Vary","Authorization")
	store,ok:=h.waterBodyStore(w);if !ok{return}
	worldID,layerID,valid:=parseLayerPath(r);if !valid{writeError(w,http.StatusBadRequest,"invalid_layer_path","worldID and layerID must be UUIDs");return}
	r.Body=http.MaxBytesReader(w,r.Body,1<<20);decoder:=json.NewDecoder(r.Body);decoder.DisallowUnknownFields()
	var input CreateWaterBodyInput
	if err:=decoder.Decode(&input);err!=nil{writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return}
	var extra any;if err:=decoder.Decode(&extra);err!=io.EOF{writeError(w,http.StatusBadRequest,"invalid_json","request must contain exactly one JSON value");return}
	if err:=ValidateWaterBodyInput(input);err!=nil{writeError(w,http.StatusBadRequest,"invalid_water_body",err.Error());return}
	principal,_:=identity.FromContext(r.Context())
	item,err:=store.CreateWaterBody(r.Context(),principal.UserID,worldID,layerID,input)
	switch{case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","terrain layer not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","water body edit access denied")
	case errors.Is(err,ErrWaterBodyLimit):writeError(w,http.StatusConflict,"water_body_limit_reached","terrain layer has reached its maximum number of water bodies")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not create water body")
	default:writeJSON(w,http.StatusCreated,item)}
}

func(h Handler)updateWaterBody(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","private, no-store");w.Header().Set("Vary","Authorization")
	store,ok:=h.waterBodyStore(w);if !ok{return}
	worldID,layerID,valid:=parseLayerPath(r);bodyID:=r.PathValue("bodyID")
	if !valid||!worldIDPattern.MatchString(bodyID){writeError(w,http.StatusBadRequest,"invalid_water_body_path","worldID, layerID and bodyID must be UUIDs");return}
	r.Body=http.MaxBytesReader(w,r.Body,1<<20);decoder:=json.NewDecoder(r.Body);decoder.DisallowUnknownFields()
	var input UpdateWaterBodyInput
	if err:=decoder.Decode(&input);err!=nil{writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return}
	var extra any;if err:=decoder.Decode(&extra);err!=io.EOF{writeError(w,http.StatusBadRequest,"invalid_json","request must contain exactly one JSON value");return}
	if input.ExpectedVersion==0||input.ExpectedVersion>uint64(1)<<63-1{writeError(w,http.StatusBadRequest,"invalid_water_body","expected_version must be a positive signed 64-bit integer");return}
	if err:=ValidateWaterBodyInput(CreateWaterBodyInput{Type:input.Type,Name:input.Name,Geometry:input.Geometry});err!=nil{writeError(w,http.StatusBadRequest,"invalid_water_body",err.Error());return}
	principal,_:=identity.FromContext(r.Context())
	item,err:=store.UpdateWaterBody(r.Context(),principal.UserID,worldID,layerID,bodyID,input)
	switch{case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","water body not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","water body edit access denied")
	case errors.Is(err,ErrVersionConflict):writeError(w,http.StatusConflict,"water_body_version_conflict","water body changed; reload it before editing")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not update water body")
	default:writeJSON(w,http.StatusOK,item)}
}

func(h Handler)deleteWaterBody(w http.ResponseWriter,r *http.Request){
	w.Header().Set("Cache-Control","private, no-store");w.Header().Set("Vary","Authorization")
	store,ok:=h.waterBodyStore(w);if !ok{return}
	worldID,layerID,valid:=parseLayerPath(r);bodyID:=r.PathValue("bodyID")
	if !valid||!worldIDPattern.MatchString(bodyID){writeError(w,http.StatusBadRequest,"invalid_water_body_path","worldID, layerID and bodyID must be UUIDs");return}
	r.Body=http.MaxBytesReader(w,r.Body,1<<20);decoder:=json.NewDecoder(r.Body);decoder.DisallowUnknownFields()
	var input deleteWaterBodyInput
	if err:=decoder.Decode(&input);err!=nil{writeError(w,http.StatusBadRequest,"invalid_json",err.Error());return}
	var extra any;if err:=decoder.Decode(&extra);err!=io.EOF{writeError(w,http.StatusBadRequest,"invalid_json","request must contain exactly one JSON value");return}
	if input.ExpectedVersion==0||input.ExpectedVersion>uint64(1)<<63-1{writeError(w,http.StatusBadRequest,"invalid_water_body","expected_version must be a positive signed 64-bit integer");return}
	principal,_:=identity.FromContext(r.Context())
	err:=store.DeleteWaterBody(r.Context(),principal.UserID,worldID,layerID,bodyID,input.ExpectedVersion)
	switch{case errors.Is(err,ErrNotFound):writeError(w,http.StatusNotFound,"not_found","water body not found")
	case errors.Is(err,ErrForbidden):writeError(w,http.StatusForbidden,"forbidden","water body edit access denied")
	case errors.Is(err,ErrVersionConflict):writeError(w,http.StatusConflict,"water_body_version_conflict","water body changed; reload it before deleting")
	case err!=nil:writeError(w,http.StatusInternalServerError,"internal_error","could not delete water body")
	default:writeJSON(w,http.StatusOK,map[string]any{"deleted":true,"id":bodyID})}
}
