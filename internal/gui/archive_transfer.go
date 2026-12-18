package gui

import (
	"errors"
	"io"
	"mime"
	"net/http"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/service"
)

func archiveAPI(mux *http.ServeMux, s *service.Service) {
	mux.HandleFunc("GET /api/archive/manage", func(w http.ResponseWriter, r *http.Request) {
		summary, err := s.ArchiveManagement()
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, summary)
	})
	mux.HandleFunc("POST /api/archive/cleanup/preview", func(w http.ResponseWriter, r *http.Request) {
		var filter engine.ArchiveCleanupFilter
		if !sessionJSON(w, r, &filter) {
			return
		}
		review, err := s.PreviewArchiveCleanup(filter)
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, review)
	})
	mux.HandleFunc("POST /api/archive/cleanup/apply", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ ID string }
		if !sessionJSON(w, r, &q) {
			return
		}
		result, err := s.ConfirmArchiveCleanup(r.Context(), q.ID)
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, result)
	})
	mux.HandleFunc("POST /api/archive/now", func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !sessionJSON(w, r, &body) {
			return
		}
		status, err := s.ArchiveNow()
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, status)
	})
	mux.HandleFunc("POST /api/archive/export", func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !sessionJSON(w, r, &body) {
			return
		}
		path, err := s.ExportArchive()
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	})
	mux.HandleFunc("POST /api/archive/preview", func(w http.ResponseWriter, r *http.Request) {
		contentType, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if contentType != "application/json" {
			http.Error(w, "JSON required", http.StatusUnsupportedMediaType)
			return
		}
		data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, service.ArchiveBundleLimit))
		if err != nil {
			http.Error(w, "unable to read backup file", http.StatusRequestEntityTooLarge)
			return
		}
		review, err := s.PreviewArchive(data)
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, review)
	})
	mux.HandleFunc("POST /api/archive/restore", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ ID string }
		if !sessionJSON(w, r, &q) {
			return
		}
		backup, err := s.ConfirmArchive(r.Context(), q.ID)
		if err != nil {
			archiveError(w, err)
			return
		}
		writeJSON(w, map[string]string{"backup": backup})
	})
	mux.HandleFunc("POST /api/archive/preferences", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ ID string }
		if !sessionJSON(w, r, &q) {
			return
		}
		if err := s.ApplyArchivePreferences(q.ID); err != nil {
			archiveError(w, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func archiveError(w http.ResponseWriter, err error) {
	status := http.StatusInternalServerError
	switch {
	case errors.Is(err, engine.ErrInvalidArchive), errors.Is(err, engine.ErrInvalidArchiveCleanup):
		status = http.StatusBadRequest
	case errors.Is(err, engine.ErrStaleArchive):
		status = http.StatusConflict
	case errors.Is(err, service.ErrArchiveLoading):
		status = http.StatusServiceUnavailable
	}
	http.Error(w, err.Error(), status)
}
