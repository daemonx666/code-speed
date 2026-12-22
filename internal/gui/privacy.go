package gui

import (
	"bytes"
	"net/http"
	"strings"

	"github.com/daemonx666/code-speed/internal/privacy"
	"github.com/daemonx666/code-speed/internal/service"
	"github.com/daemonx666/code-speed/internal/settings"
)

// masker keeps each project's stand-in for as long as the app runs.
var masker = privacy.New()

// settingsAnswer marks an answer that holds the settings (writeSettings).
const settingsAnswer = "X-Settings-Answer"

// unmasked are the answers privacy leaves alone: what the price editor
// saves back, exports (the user asked for the file) and the library,
// which shows no usage. Answers with the settings mark themselves.
var unmasked = []string{"/api/prices", "/api/export", "/api/session/export", "/api/share/save", "/api/locale"}

func maskedPath(p string) bool {
	if !strings.HasPrefix(p, "/api/") || strings.HasPrefix(p, "/api/library/") {
		return false
	}
	for _, u := range unmasked {
		if p == u {
			return false
		}
	}
	return true
}

func privacyOpts(st settings.Settings, acceptLanguage string) privacy.Opts {
	o := privacy.Opts{Name: "Project %d", Amount: st.Currency.Masked()}
	if Lang(st, acceptLanguage) == settings.LangZH {
		o.Name = "项目 %d"
	}
	return o
}

// withPrivacy runs the API's JSON answers through the masker while
// privacy is on.
func withPrivacy(s *service.Service, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		st := s.Settings()
		if !st.Privacy || !maskedPath(r.URL.Path) {
			next.ServeHTTP(w, r)
			return
		}
		rec := &recorder{header: http.Header{}, code: http.StatusOK}
		next.ServeHTTP(rec, r)
		body := rec.buf.Bytes()
		settings := rec.header.Get(settingsAnswer) != ""
		rec.header.Del(settingsAnswer)
		if !settings && strings.HasPrefix(rec.header.Get("Content-Type"), "application/json") && rec.code < 300 {
			body = masker.JSON(body, privacyOpts(st, r.Header.Get("Accept-Language")))
			rec.header.Del("Content-Length")
		}
		for k, v := range rec.header {
			w.Header()[k] = v
		}
		w.WriteHeader(rec.code)
		w.Write(body)
	})
}

type recorder struct {
	header http.Header
	buf    bytes.Buffer
	code   int
	wrote  bool
}

func (r *recorder) Header() http.Header { return r.header }
func (r *recorder) WriteHeader(code int) {
	if !r.wrote {
		r.code, r.wrote = code, true
	}
}
func (r *recorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.buf.Write(b)
}
