package health

import (
	"encoding/json"
	"net/http"
	"time"
)

type response struct {
	Status string `json:"status"`
	Time   string `json:"time"`
}

func Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /readyz", readyz)
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	write(w, http.StatusOK, response{Status: "ok", Time: time.Now().UTC().Format(time.RFC3339Nano)})
}

func readyz(w http.ResponseWriter, _ *http.Request) {
	// Readiness will include dependency checks when external services are introduced.
	write(w, http.StatusOK, response{Status: "ready", Time: time.Now().UTC().Format(time.RFC3339Nano)})
}

func write(w http.ResponseWriter, status int, body response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
