package handlers

import (
	"io/fs"
	"net/http"
	"time"

	"github.com/ivancarlosti/fireconverter/internal/auth"
	"github.com/ivancarlosti/fireconverter/internal/config"
	"github.com/ivancarlosti/fireconverter/internal/jobs"
	"github.com/ivancarlosti/fireconverter/internal/version"
)

// Server holds the dependencies of the HTTP layer.
type Server struct {
	cfg     *config.Config
	jobs    *jobs.Manager
	auth    *auth.Manager
	assets  fs.FS
	started time.Time
}

// New builds the HTTP layer.
func New(cfg *config.Config, manager *jobs.Manager, assets fs.FS) *Server {
	return &Server{cfg: cfg, jobs: manager, auth: auth.New(cfg), assets: assets, started: time.Now()}
}

// Handler returns the complete handler tree.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /api/health", s.handleHealth)
	mux.HandleFunc("GET /api/version", s.handleVersion)
	mux.HandleFunc("GET /api/formats", s.handleFormats)

	mux.HandleFunc("GET /login", s.handleLoginPage)
	mux.HandleFunc("GET /api/auth/session", s.handleAuthSession)
	mux.HandleFunc("POST /api/auth/account/login", s.handleAccountLogin)
	mux.HandleFunc("GET /api/auth/callback", s.handleKeycloakCallback)
	mux.HandleFunc("POST /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET /api/auth/logout", s.handleLogout)
	mux.HandleFunc("GET "+authCompletePath, s.handleAuthComplete)
	mux.HandleFunc("GET /auth/complete.js", s.handleAuthCompleteScript)

	// Only server conversion needs the login. Health, formats and the SPA stay
	// public so on-device conversion works on an instance with auth enabled.
	mux.HandleFunc("POST /api/jobs", s.requireAuth(s.handleCreateJob))
	mux.HandleFunc("GET /api/jobs/{id}", s.requireAuth(s.handleGetJob))
	mux.HandleFunc("POST /api/jobs/{id}/confirm", s.requireAuth(s.handleConfirmJob))
	mux.HandleFunc("POST /api/jobs/{id}/cancel", s.requireAuth(s.handleCancelJob))
	mux.HandleFunc("GET /api/jobs/{id}/download", s.requireAuth(s.handleDownloadJob))
	mux.HandleFunc("DELETE /api/jobs/{id}", s.requireAuth(s.handleDeleteJob))

	mux.Handle("/", s.spa())

	return s.middleware(mux)
}

// requireAuth blocks the job API when AUTH_METHOD is not none and the request
// has no valid session cookie.
func (s *Server) requireAuth(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !s.auth.Enabled() {
			next(w, r)
			return
		}
		if _, ok := s.auth.Session(r); ok {
			next(w, r)
			return
		}
		w.Header().Set("WWW-Authenticate", "Cookie")
		writeError(w, http.StatusUnauthorized, "unauthorized", "sign in to use server conversion")
	}
}

// buildInfo is the version payload used by health and version.
func buildInfo() version.Info {
	return version.Get()
}
