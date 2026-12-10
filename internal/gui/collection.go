package gui

import (
	"net/http"
	"slices"
	"time"

	"github.com/daemonx666/code-speed/internal/engine"
	"github.com/daemonx666/code-speed/internal/monitor"
	"github.com/daemonx666/code-speed/internal/pricing"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/source"
	"github.com/daemonx666/code-speed/internal/usage"
)

func registerCollectionRoutes(mux *http.ServeMux, s *service.Service, post func(http.ResponseWriter, *http.Request, any) bool) {
	mux.HandleFunc("GET /api/sources/{id}/diagnostics", func(w http.ResponseWriter, r *http.Request) {
		id := usage.Source(r.PathValue("id"))
		spec, ok := source.Lookup(id)
		if !ok {
			http.NotFound(w, r)
			return
		}
		m := s.Monitor()
		paths := s.SourcePaths(spec)
		paths = slices.DeleteFunc(paths, func(path string) bool { return path == "" })
		slices.Sort(paths)
		st := struct {
			monitor.CollectionStatus
			engine.ToolUsage
			Paths    []string `json:"paths"`
			Enabled  bool     `json:"enabled"`
			Detected bool     `json:"detected"`
			Ready    bool     `json:"ready"`
		}{
			CollectionStatus: m.CollectionStatuses()[id],
			ToolUsage:        m.Engine.TodayToolUsage(time.Now(), id),
			Paths:            slices.Compact(paths), Enabled: s.Settings().Enabled(id),
			Detected: spec.Detected(), Ready: s.Ready(),
		}
		writeJSON(w, st)
	})

	mux.HandleFunc("GET /api/prices/models", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, s.Monitor().Engine.Prices().BindingTargets())
	})

	mux.HandleFunc("POST /api/prices/bind", func(w http.ResponseWriter, r *http.Request) {
		var binding pricing.Binding
		if !post(w, r, &binding) {
			return
		}
		if err := s.BindPrice(binding); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		c, err := s.CustomPrices()
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, c.Bindings)
	})
}
