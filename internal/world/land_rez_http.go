package world

import (
	"errors"
	"context"
	"net/http"

	"github.com/danggiatri6-spec/inrealm/internal/identity"
)

type LandRezStore interface {
	RezLandLinkset(ctx context.Context, userID, instanceID string, in RezLandLinksetInput) (RezLandLinksetResult, error)
}

type LandRezHandler struct { Store LandRezStore }

func (h LandRezHandler) Register(mux *http.ServeMux, auth identity.Authenticator) {
	mux.Handle("POST /api/v1/instances/{instanceID}/land-linksets",auth.Middleware(http.HandlerFunc(h.rez)))
}

func (h LandRezHandler) rez(w http.ResponseWriter,r *http.Request) {
	instanceID:=r.PathValue("instanceID")
	if !uuidPattern.MatchString(instanceID) {
		writeError(w,http.StatusBadRequest,"invalid_instance_id","instanceID must be a UUID")
		return
	}
	var in RezLandLinksetInput
	if err:=decodeJSON(w,r,&in);err!=nil {
		writeError(w,http.StatusBadRequest,"invalid_json",err.Error())
		return
	}
	principal,_:=identity.FromContext(r.Context())
	result,err:=h.Store.RezLandLinkset(r.Context(),principal.UserID,instanceID,in)
	switch {
	case errors.Is(err,ErrNotFound):
		writeError(w,http.StatusNotFound,"not_found","world instance, region or parcel not found")
	case errors.Is(err,ErrEntityForbidden):
		writeError(w,http.StatusForbidden,"forbidden","an active world editor session is required")
	case errors.Is(err,ErrLandBuildForbidden):
		writeError(w,http.StatusForbidden,"build_forbidden","parcel policy or ownership does not permit this rez")
	case errors.Is(err,ErrLandQuotaExceeded):
		writeError(w,http.StatusConflict,"land_impact_quota_exceeded","parcel, owner pool or region Land Impact capacity would be exceeded")
	case errors.Is(err,ErrLandAccountingUnknown):
		writeError(w,http.StatusConflict,"land_impact_accounting_unknown","existing active linksets have unknown Land Impact and must be reconciled before rez")
	case errors.Is(err,ErrLandRegionIntegrity):
		writeError(w,http.StatusConflict,"land_region_integrity","land region allocation is inconsistent")
	case errors.Is(err,ErrInvalidLandMutation):
		writeError(w,http.StatusBadRequest,"invalid_land_linkset",err.Error())
	case errors.Is(err,ErrLandForbidden):
		writeError(w,http.StatusForbidden,"forbidden","land mutation is not permitted")
	case err!=nil:
		writeError(w,http.StatusInternalServerError,"land_rez_failed","could not rez linkset")
	default:
		writeJSON(w,http.StatusCreated,result)
	}
}
