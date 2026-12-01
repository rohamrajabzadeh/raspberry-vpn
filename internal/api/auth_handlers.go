package api

import (
	"net/http"
	"strconv"
	"time"

	"github.com/rohamrajabzadeh/raspberry-vpn/internal/auth"
)

// maxUsernameLen bounds the login username (the real one is short; anything
// longer is noise or an attack).
const maxUsernameLen = 64

func (s *Server) handleLogin(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := decodeJSONLimit(w, r, &req, loginBodyLimit); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}

	ip := clientIP(r)
	// Count the attempt before doing any work: a burst of parallel requests
	// must not all get past the limiter.
	if !s.limiter.Attempt(ip) {
		retry := s.limiter.RetryAfter(ip)
		w.Header().Set("Retry-After", strconv.Itoa(int(retry.Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
		return
	}

	// One or two hashes at a time; shed the rest rather than queue them.
	select {
	case s.verifySem <- struct{}{}:
		defer func() { <-s.verifySem }()
	default:
		w.Header().Set("Retry-After", "2")
		writeErr(w, http.StatusTooManyRequests, "busy", "sign-in is busy, try again in a moment")
		return
	}

	s.authMu.RLock()
	hash, admin, epoch := s.cfg.AdminPassHash, s.cfg.AdminUser, s.cfg.SessionEpoch
	s.authMu.RUnlock()

	// Verify even when the username or lengths are wrong, so the response
	// time does not reveal which part failed.
	password := req.Password
	if len(password) > auth.MaxPasswordLen {
		password = password[:auth.MaxPasswordLen]
	}
	ok, err := auth.VerifyPassword(password, hash)
	if err != nil || !ok || req.Username != admin ||
		len(req.Username) > maxUsernameLen || len(req.Password) > auth.MaxPasswordLen {
		// The submitted username is untrusted input from an unauthenticated
		// client; the audit trail records where the attempt came from, not it.
		s.logEvent("anonymous", "auth.login", false, map[string]any{"ip": ip})
		writeErr(w, http.StatusUnauthorized, "invalid_credentials", "invalid username or password")
		return
	}
	s.limiter.Reset(ip)

	token, _, err := s.tokens.Issue(admin, epoch)
	if err != nil {
		internalErr(w, "issue session token", err)
		return
	}
	http.SetCookie(w, s.sessionCookie(token, int(auth.TokenTTL.Seconds())))
	s.logEvent(admin, "auth.login", true, map[string]any{"ip": ip})
	writeJSON(w, http.StatusOK, map[string]any{"username": admin})
}

// handleLogout ends the session. With a valid session it revokes every
// issued token (there is one admin, so "sign out" means "sign out
// everywhere"); without one it only clears the cookie, so an anonymous
// request cannot sign the admin out.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	if user, ok := s.authUser(r); ok && r.Header.Get("X-Requested-With") == "ResberryVPN" {
		if err := s.bumpSessionEpoch(nil); err != nil {
			internalErr(w, "save config", err)
			return
		}
		s.logEvent(user, "auth.logout", true, nil)
	}
	http.SetCookie(w, s.sessionCookie("", -1))
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleMe(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{"username": s.actor(r)})
}

func (s *Server) handleChangePassword(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Current string `json:"current"`
		New     string `json:"new"`
	}
	if err := decodeJSONLimit(w, r, &req, loginBodyLimit); err != nil {
		writeErr(w, http.StatusBadRequest, "bad_request", "invalid body")
		return
	}
	if len(req.New) < auth.MinPasswordLen || len(req.New) > auth.MaxPasswordLen {
		writeErr(w, http.StatusBadRequest, "weak_password",
			"new password must be between "+strconv.Itoa(auth.MinPasswordLen)+" and "+strconv.Itoa(auth.MaxPasswordLen)+" characters")
		return
	}

	// Same limits as login: this endpoint also checks a password guess.
	ip := clientIP(r)
	if !s.limiter.Attempt(ip) {
		w.Header().Set("Retry-After", strconv.Itoa(int(s.limiter.RetryAfter(ip).Seconds())+1))
		writeErr(w, http.StatusTooManyRequests, "rate_limited", "too many attempts, try again later")
		return
	}
	s.verifySem <- struct{}{}
	defer func() { <-s.verifySem }()

	s.authMu.RLock()
	hash := s.cfg.AdminPassHash
	s.authMu.RUnlock()
	current := req.Current
	if len(current) > auth.MaxPasswordLen {
		current = current[:auth.MaxPasswordLen]
	}
	if ok, err := auth.VerifyPassword(current, hash); err != nil || !ok {
		writeErr(w, http.StatusForbidden, "invalid_credentials", "current password is incorrect")
		return
	}
	s.limiter.Reset(ip)

	newHash, err := auth.HashPassword(req.New)
	if err != nil {
		internalErr(w, "hash password", err)
		return
	}
	// New password and a new epoch in one save: every other session is
	// signed out, including any stolen cookie.
	if err := s.bumpSessionEpoch(&newHash); err != nil {
		internalErr(w, "save config", err)
		return
	}

	// Keep this browser signed in under the new epoch.
	s.authMu.RLock()
	admin, epoch := s.cfg.AdminUser, s.cfg.SessionEpoch
	s.authMu.RUnlock()
	if token, _, err := s.tokens.Issue(admin, epoch); err == nil {
		http.SetCookie(w, s.sessionCookie(token, int(auth.TokenTTL.Seconds())))
	}
	s.logEvent(s.actor(r), "auth.password_change", true, nil)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

// bumpSessionEpoch advances the session epoch (revoking all tokens) and, if
// newHash is given, replaces the password hash. The file is written first;
// memory changes only when that succeeded, so a failed save cannot leave the
// running daemon and the next boot disagreeing about the password.
func (s *Server) bumpSessionEpoch(newHash *string) error {
	s.authMu.Lock()
	defer s.authMu.Unlock()
	next := *s.cfg
	next.SessionEpoch = time.Now().UnixNano()
	if next.SessionEpoch <= s.cfg.SessionEpoch {
		next.SessionEpoch = s.cfg.SessionEpoch + 1
	}
	if newHash != nil {
		next.AdminPassHash = *newHash
	}
	if err := next.Save(s.configPath()); err != nil {
		return err
	}
	s.cfg.SessionEpoch = next.SessionEpoch
	s.cfg.AdminPassHash = next.AdminPassHash
	return nil
}

// sessionCookie builds the session cookie. Max-Age (not an absolute Expires)
// is used because a Pi has no battery clock: after a long power-off its time
// can be wrong until NTP syncs, and an Expires computed from it would arrive
// already expired. Secure is set whenever the panel is served over TLS.
func (s *Server) sessionCookie(value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     auth.CookieName,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   s.cfg.PanelTLS,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   maxAge,
	}
}

func (s *Server) configPath() string {
	if s.cfg.SourcePath != "" {
		return s.cfg.SourcePath
	}
	return "/etc/resberry/config.yaml"
}
