package gui

import (
	"net/http"
	"time"

	"github.com/daemonx666/code-speed/internal/service"
)

func icloudAPI(mux *http.ServeMux, s *service.Service) {
	mux.HandleFunc("GET /api/icloud/usage", func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		from, to := q.Get("from"), q.Get("to")
		if !icloudDate(from) || !icloudDate(to) || (to != "" && from > to) {
			http.Error(w, "invalid usage dates", http.StatusBadRequest)
			return
		}
		writeJSON(w, s.ICloudUsage(from, to))
	})
	mux.HandleFunc("POST /api/icloud/sync", func(w http.ResponseWriter, r *http.Request) {
		var body struct{}
		if !sessionJSON(w, r, &body) {
			return
		}
		if !s.RequestICloudSync() {
			http.Error(w, "iCloud Drive sync is disabled or unavailable on this platform", http.StatusConflict)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
}

func icloudDate(date string) bool {
	if date == "" {
		return true
	}
	t, err := time.Parse(time.DateOnly, date)
	return err == nil && t.Format(time.DateOnly) == date
}
