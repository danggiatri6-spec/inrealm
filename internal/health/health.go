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

func Register(mux *http.ServeMux, checkReady func() error) {
	mux.HandleFunc("GET /healthz", healthz)
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		if checkReady != nil {
			if err := checkReady(); err != nil {
				write(w, http.StatusServiceUnavailable, response{Status: "not_ready: " + err.Error(), Time: time.Now().UTC().Format(time.RFC3339Nano)})
				return
			}
		}
		write(w, http.StatusOK, response{Status: "ready", Time: time.Now().UTC().Format(time.RFC3339Nano)})
	})
}

func healthz(w http.ResponseWriter, _ *http.Request) {
	write(w, http.StatusOK, response{Status: "ok", Time: time.Now().UTC().Format(time.RFC3339Nano)})
}

func write(w http.ResponseWriter, status int, body response) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
