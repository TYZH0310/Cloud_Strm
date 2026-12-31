package app

import (
	"errors"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"cloudstrm/internal/store"
)

const sessionCookieName = "cloudstrm_session"
const sessionTTL = 7 * 24 * time.Hour

type sessionStore struct {
	mu     sync.Mutex
	tokens map[string]time.Time
	now    func() time.Time
}

func newSessionStore(now func() time.Time) *sessionStore {
	return &sessionStore{tokens: make(map[string]time.Time), now: now}
}

func (s *sessionStore) Create() string {
	tok := store.RandomToken(32)
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, exp := range s.tokens {
		if !now.Before(exp) {
			delete(s.tokens, k)
		}
	}
	s.tokens[tok] = now.Add(sessionTTL)
	return tok
}

func (s *sessionStore) Valid(tok string) bool {
	if tok == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	exp, ok := s.tokens[tok]
	if !ok {
		return false
	}
	if !s.now().Before(exp) {
		delete(s.tokens, tok)
		return false
	}
	return true
}

func (s *sessionStore) Delete(tok string) {
	s.mu.Lock()
	delete(s.tokens, tok)
	s.mu.Unlock()
}

// loginLimiter is an in-memory per-client-IP failed-login limiter.
type loginLimiter struct {
	mu       sync.Mutex
	failures map[string][]time.Time
	now      func() time.Time
	window   time.Duration
	max      int
}

func newLoginLimiter(now func() time.Time) *loginLimiter {
	return &loginLimiter{failures: make(map[string][]time.Time), now: now, window: time.Minute, max: 15}
}

func (l *loginLimiter) recentLocked(key string) []time.Time {
	cutoff := l.now().Add(-l.window)
	old := l.failures[key]
	kept := old[:0]
	for _, t := range old {
		if t.After(cutoff) {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.failures, key)
	} else {
		l.failures[key] = kept
	}
	return kept
}

func (l *loginLimiter) Allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.recentLocked(key)) < l.max
}

func (l *loginLimiter) Fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	r := l.recentLocked(key)
	l.failures[key] = append(r, l.now())
}

func (l *loginLimiter) Reset(key string) {
	l.mu.Lock()
	delete(l.failures, key)
	l.mu.Unlock()
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	return strings.EqualFold(proto, "https")
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, tok string) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    tok,
		Path:     "/",
		MaxAge:   int(sessionTTL / time.Second),
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     sessionCookieName,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) sessionFromRequest(r *http.Request) string {
	c, err := r.Cookie(sessionCookieName)
	if err != nil {
		return ""
	}
	return c.Value
}

func (s *Server) isAuthenticated(r *http.Request) bool {
	return s.sessions.Valid(s.sessionFromRequest(r))
}

func (s *Server) requireAuth(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !s.isAuthenticated(r) {
			writeError(w, http.StatusUnauthorized, "登录已失效，请重新登录")
			return
		}
		next(w, r)
	})
}

func (s *Server) handleStatus(w http.ResponseWriter, r *http.Request) {
	st := s.store.Snapshot()
	writeJSON(w, http.StatusOK, map[string]any{
		"setup_required": st.Admin == nil,
		"authenticated":  s.isAuthenticated(r),
		"version":        s.version,
	})
}

func (s *Server) handleSetup(w http.ResponseWriter, r *http.Request) {
	if !requireJSON(w, r) {
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	if err := s.store.SetupAdmin(in.Password); err != nil {
		switch {
		case errors.Is(err, store.ErrAdminExists):
			writeError(w, http.StatusConflict, "管理员已经初始化，请直接登录")
		default:
			writeError(w, http.StatusBadRequest, err.Error())
		}
		return
	}
	tok := s.sessions.Create()
	s.setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	if !requireJSON(w, r) {
		return
	}
	st := s.store.Snapshot()
	if st.Admin == nil {
		writeError(w, http.StatusConflict, "请先创建管理员密码")
		return
	}
	key := clientIP(r)
	if !s.limiter.Allow(key) {
		writeError(w, http.StatusTooManyRequests, "登录尝试过于频繁，请一分钟后再试")
		return
	}
	var in struct {
		Password string `json:"password"`
	}
	if err := decodeJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	ok, err := s.store.VerifyPassword(in.Password)
	if err != nil {
		s.serverError(w, "验证管理员密码失败", err)
		return
	}
	if !ok {
		s.limiter.Fail(key)
		writeError(w, http.StatusUnauthorized, "密码错误")
		return
	}
	s.limiter.Reset(key)
	tok := s.sessions.Create()
	s.setSessionCookie(w, r, tok)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	tok := s.sessionFromRequest(r)
	if tok != "" {
		s.sessions.Delete(tok)
	}
	s.clearSessionCookie(w, r)
	w.WriteHeader(http.StatusNoContent)
}
