package gui

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"

	"github.com/daemonx666/code-speed/internal/service"
)

func sessionAPI(mux *http.ServeMux, s *service.Service) {
	mux.HandleFunc("POST /api/sessions/cost", func(w http.ResponseWriter, r *http.Request) {
		var q service.CostSessionQuery
		if !sessionJSON(w, r, &q) {
			return
		}
		if q.Dimension == "project" && s.Settings().Privacy {
			q.Name = masker.Real(q.Name) // the panel only knows the stand-in
		}
		list, err := s.CostSessions(r.Context(), q)
		if err != nil {
			sessionError(w, err)
			return
		}
		writeJSON(w, list)
	})
	mux.HandleFunc("POST /api/sessions/search", func(w http.ResponseWriter, r *http.Request) {
		var q service.SessionSearch
		if !sessionJSON(w, r, &q) {
			return
		}
		list, err := s.SearchSessions(r.Context(), q)
		if err != nil {
			sessionError(w, err)
			return
		}
		writeJSON(w, list)
	})
	mux.HandleFunc("POST /api/sessions/messages/search", func(w http.ResponseWriter, r *http.Request) {
		var q service.SessionSearch
		if !sessionJSON(w, r, &q) {
			return
		}
		result, err := s.SearchSessionMessages(r.Context(), q)
		if err != nil {
			sessionError(w, err)
			return
		}
		writeJSON(w, result)
	})
	mux.HandleFunc("GET /api/session/conversation", func(w http.ResponseWriter, r *http.Request) {
		m, err := s.SessionConversation(r.Context(), r.URL.Query().Get("id"))
		if err != nil {
			sessionError(w, err)
			return
		}
		writeJSON(w, m)
	})
	mux.HandleFunc("POST /api/session/export", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ ID string }
		if !sessionJSON(w, r, &body) {
			return
		}
		path, err := s.ExportSession(r.Context(), body.ID)
		if err != nil {
			sessionError(w, err)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	})
	mux.HandleFunc("POST /api/session/project", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ ID string }
		if !sessionJSON(w, r, &body) {
			return
		}
		if err := s.OpenSessionProject(r.Context(), body.ID); err != nil {
			sessionError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func sessionJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if contentType != "application/json" {
		http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
		return false
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v); err != nil {
		http.Error(w, "invalid session request", http.StatusBadRequest)
		return false
	}
	return true
}

func sessionError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, service.ErrSessionDates), errors.Is(err, service.ErrCostSessionQuery):
		http.Error(w, err.Error(), http.StatusBadRequest)
	case errors.Is(err, service.ErrNoSessionLog), errors.Is(err, service.ErrNoTranscript), errors.Is(err, service.ErrNoProjectDir):
		http.Error(w, err.Error(), http.StatusNotFound)
	default:
		http.Error(w, "session action failed", http.StatusInternalServerError)
	}
}
