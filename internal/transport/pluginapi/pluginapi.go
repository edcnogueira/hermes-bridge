package pluginapi

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/jamillosantos/logctx"
	"go.uber.org/zap"

	"github.com/edcnogueira/hermes-bridge/internal/bridge"
	"github.com/edcnogueira/hermes-bridge/internal/transport"
)

const (
	defaultWait = 25
	maxWait     = 30
	maxUpload   = 50 << 20
	maxJSONBody = 8 << 20
)

type api struct {
	bridge *bridge.Bridge
}

func Handler(b *bridge.Bridge, token string) http.Handler {
	a := &api{bridge: b}
	v1 := http.NewServeMux()
	v1.HandleFunc("GET /v1/poll", a.poll)
	v1.HandleFunc("POST /v1/commands/{id}/result", a.result)
	v1.HandleFunc("PUT /v1/jobs/{id}/files/{name}", a.upload)
	v1.HandleFunc("POST /v1/jobs/{id}/done", a.done)

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", transport.Healthz)
	mux.Handle("/", transport.RequireBearer(token, v1))
	return mux
}

func (a *api) poll(w http.ResponseWriter, r *http.Request) {
	wait := defaultWait
	if raw := r.URL.Query().Get("wait"); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil {
			http.Error(w, "wait must be a number of seconds", http.StatusBadRequest)
			return
		}
		wait = min(max(n, 0), maxWait)
	}
	cmd, ok := a.bridge.Poll(r.Context(), time.Duration(wait)*time.Second)
	if !ok {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(cmd)
}

func (a *api) result(w http.ResponseWriter, r *http.Request) {
	var res bridge.Result
	if !decode(w, r, &res) {
		return
	}
	if !a.bridge.Answer(r.Context(), r.PathValue("id"), res) {
		http.Error(w, "unknown, expired or already answered command", http.StatusNotFound)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (a *api) upload(w http.ResponseWriter, r *http.Request) {
	a.reply(w, r, a.bridge.SaveFile(r.PathValue("id"), r.PathValue("name"), http.MaxBytesReader(w, r.Body, maxUpload)))
}

func (a *api) done(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Status int      `json:"status"`
		Result string   `json:"result"`
		Files  []string `json:"files"`
	}
	if !decode(w, r, &body) {
		return
	}
	a.reply(w, r, a.bridge.FinishJob(r.Context(), r.PathValue("id"), body.Status, body.Result, body.Files))
}

func (a *api) reply(w http.ResponseWriter, r *http.Request, err error) {
	var tooLarge *http.MaxBytesError
	switch {
	case err == nil:
		w.WriteHeader(http.StatusNoContent)
	case errors.Is(err, bridge.ErrUnknownJob):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, bridge.ErrBadName):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.As(err, &tooLarge):
		http.Error(w, "file larger than 50 MiB", http.StatusRequestEntityTooLarge)
	default:
		logctx.Error(r.Context(), "plugin request failed", zap.String("path", r.URL.Path), zap.Error(err))
		http.Error(w, "internal error", http.StatusInternalServerError)
	}
}

func decode(w http.ResponseWriter, r *http.Request, into any) bool {
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxJSONBody)).Decode(into); err != nil {
		http.Error(w, "invalid JSON body: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}
