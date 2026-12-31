package app

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"net/http"
	"strings"
	"sync"
	"time"

	"cloudstrm/internal/quark"
	"cloudstrm/internal/store"
	"cloudstrm/internal/syncer"
	"cloudstrm/web"
)

// Version can be overridden with -ldflags "-X cloudstrm/internal/app.Version=...".
var Version = "1.1.0"

type Server struct {
	version   string
	dataDir   string
	store     *store.Store
	quark     *quark.Client
	manager   *syncer.Manager
	scheduler *syncer.Scheduler
	sessions  *sessionStore
	limiter   *loginLimiter
	now       func() time.Time
	mux       *http.ServeMux
	configMu  sync.Mutex
}

type Options struct {
	Version   string
	DataDir   string
	Store     *store.Store
	Quark     *quark.Client
	Manager   *syncer.Manager
	Scheduler *syncer.Scheduler
	Now       func() time.Time
}

func NewServer(opts Options) (*Server, error) {
	now := opts.Now
	if now == nil {
		now = time.Now
	}
	version := opts.Version
	if version == "" {
		version = Version
	}
	s := &Server{
		version:   version,
		dataDir:   opts.DataDir,
		store:     opts.Store,
		quark:     opts.Quark,
		manager:   opts.Manager,
		scheduler: opts.Scheduler,
		now:       now,
		mux:       http.NewServeMux(),
	}
	s.sessions = newSessionStore(now)
	s.limiter = newLoginLimiter(now)
	if err := s.routes(); err != nil {
		return nil, err
	}
	return s, nil
}

func (s *Server) routes() error {
	staticFS, err := web.Static()
	if err != nil {
		return err
	}
	static := http.FileServer(http.FS(staticFS))

	s.mux.HandleFunc("GET /api/status", s.handleStatus)
	s.mux.HandleFunc("POST /api/setup", s.handleSetup)
	s.mux.HandleFunc("POST /api/login", s.handleLogin)
	s.mux.HandleFunc("POST /api/logout", s.handleLogout)

	s.mux.Handle("GET /api/overview", s.requireAuth(s.handleOverview))
	s.mux.Handle("GET /api/tasks", s.requireAuth(s.handleListTasks))
	s.mux.Handle("POST /api/tasks", s.requireAuth(s.handleCreateTask))
	s.mux.Handle("GET /api/tasks/{id}", s.requireAuth(s.handleGetTask))
	s.mux.Handle("PUT /api/tasks/{id}", s.requireAuth(s.handleUpdateTask))
	s.mux.Handle("DELETE /api/tasks/{id}", s.requireAuth(s.handleDeleteTask))
	s.mux.Handle("POST /api/tasks/{id}/run", s.requireAuth(s.handleRunTask))
	s.mux.Handle("POST /api/tasks/{id}/cancel", s.requireAuth(s.handleCancelTask))
	s.mux.Handle("GET /api/tasks/{id}/runs", s.requireAuth(s.handleTaskRuns))
	s.mux.Handle("GET /api/tasks/{id}/runs/{runID}", s.requireAuth(s.handleGetRun))

	s.mux.Handle("GET /api/quark/status", s.requireAuth(s.handleQuarkStatus))
	s.mux.Handle("POST /api/quark/qr", s.requireAuth(s.handleQuarkQR))
	s.mux.Handle("GET /api/quark/qr/{session}", s.requireAuth(s.handleQuarkPoll))
	s.mux.Handle("POST /api/quark/refresh", s.requireAuth(s.handleQuarkRefresh))
	s.mux.Handle("POST /api/quark/disconnect", s.requireAuth(s.handleQuarkDisconnect))
	s.mux.Handle("GET /api/quark/files", s.requireAuth(s.handleQuarkFiles))

	apiNotFound := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "API 不存在")
	})
	// Method-specific fallbacks coexist with "GET /" (the static subtree).
	// A method-less "/api/" pattern would conflict with the more general static
	// pattern under Go's ServeMux precedence rules.
	for _, method := range []string{"GET", "POST", "PUT", "DELETE", "PATCH"} {
		s.mux.Handle(method+" /api/", apiNotFound)
		s.mux.Handle(method+" /api", apiNotFound)
	}

	serveStatic := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.tryServePlayback(w, r) {
			return
		}
		w.Header().Set("Cache-Control", "no-cache")
		static.ServeHTTP(w, r)
	})
	s.mux.Handle("GET /", serveStatic)
	return nil
}

// Handler returns the complete HTTP handler with security headers.
func (s *Server) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self'; script-src 'self'; connect-src 'self'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'")
		s.mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) serverError(w http.ResponseWriter, msg string, err error) {
	log.Printf("ERROR %s: %v", msg, err)
	writeError(w, http.StatusInternalServerError, msg+"，请查看服务端日志")
}

func requireJSON(w http.ResponseWriter, r *http.Request) bool {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		writeError(w, http.StatusUnsupportedMediaType, "请求必须使用 Content-Type: application/json")
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) error {
	if !requireJSON(w, r) {
		return errors.New("请求必须使用 Content-Type: application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return fmt.Errorf("请求 JSON 无效: %v", err)
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		return fmt.Errorf("请求只能包含一个 JSON 对象")
	}
	return nil
}

// quarkFailure maps client errors to HTTP statuses without exposing secrets.
func (s *Server) quarkFailure(w http.ResponseWriter, msg string, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, quark.ErrNotLoggedIn):
		status = http.StatusConflict
		msg = quark.ErrNotLoggedIn.Error()
	case errors.Is(err, quark.ErrReauthNeeded):
		status = http.StatusConflict
		msg = quark.ErrReauthNeeded.Error()
	case errors.Is(err, quark.ErrQRSession):
		status = http.StatusNotFound
		msg = quark.ErrQRSession.Error()
	}
	if status == http.StatusBadGateway {
		msg = msg + ": " + err.Error()
	}
	writeError(w, status, msg)
}
