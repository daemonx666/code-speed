package gui

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/share"
)

// maxShare is the largest picture the panel may save.
const maxShare = 32 << 20

// shareAPI serves the pictures to share:
//
//	GET  /api/share/years                       the years with data, latest first
//	GET  /api/share/year?year=2026&cost=1&theme=dark   the year in review (SVG)
//	GET  /api/share/card?items=a,b&theme=auto&cost=1   a GitHub profile card (SVG)
//	GET  /api/share/activity?metric=tokens&theme=dark  the activity calendar (SVG)
//	POST /api/share/save  {name, kind: png|svg, data: base64}  to Downloads, never over a file
//
// Amounts show only when asked for, and never in privacy mode.
func shareAPI(mux *http.ServeMux, s *service.Service) {
	opts := func(r *http.Request) share.Options {
		st := s.Settings()
		q := r.URL.Query()
		o := share.Options{Theme: q.Get("theme"), Lang: Lang(st, r.Header.Get("Accept-Language")), Count: st.Count}
		if q.Get("cost") == "1" && !st.Privacy {
			o.Money = st.Currency.Format
		}
		return o
	}
	svg := func(w http.ResponseWriter, b []byte) {
		w.Header().Set("Content-Type", "image/svg+xml")
		w.Header().Set("Cache-Control", "no-store")
		w.Write(b)
	}
	mux.HandleFunc("GET /api/share/years", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, s.Monitor().Engine.Years())
	})
	mux.HandleFunc("GET /api/share/year", func(w http.ResponseWriter, r *http.Request) {
		now := time.Now()
		year, err := strconv.Atoi(r.URL.Query().Get("year"))
		if err != nil || year < 2000 || year > now.Year() {
			year = now.Year()
		}
		y := s.Monitor().Engine.Year(now.UnixMilli(), year)
		w.Header().Set("X-Active-Days", strconv.Itoa(y.ActiveDays)) // the panel notes a thin year
		svg(w, share.Year(y, opts(r)))
	})
	mux.HandleFunc("GET /api/share/card", func(w http.ResponseWriter, r *http.Request) {
		var items []string
		for _, it := range strings.Split(r.URL.Query().Get("items"), ",") {
			if it != "" && len(items) < share.MaxCardItems {
				items = append(items, it)
			}
		}
		svg(w, share.Card(s.Monitor().Engine.Card(time.Now().UnixMilli()), items, opts(r)))
	})
	mux.HandleFunc("GET /api/share/activity", func(w http.ResponseWriter, r *http.Request) {
		svg(w, share.Activity(s.Monitor().Engine.Activity(time.Now().UnixMilli()), r.URL.Query().Get("metric"), opts(r)))
	})
	mux.HandleFunc("POST /api/share/save", func(w http.ResponseWriter, r *http.Request) {
		var body struct{ Name, Kind, Data string }
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxShare*4/3+1024)).Decode(&body); err != nil {
			http.Error(w, "bad request", http.StatusBadRequest)
			return
		}
		data, err := base64.StdEncoding.DecodeString(body.Data)
		if err != nil || len(data) == 0 || len(data) > maxShare {
			http.Error(w, "bad picture", http.StatusBadRequest)
			return
		}
		path, err := s.SaveShare(body.Name, body.Kind, data)
		if errors.Is(err, service.ErrShareName) {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]string{"path": path})
	})
}
