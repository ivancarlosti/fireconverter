package handlers

import (
	"errors"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/ivancarlosti/fireconverter/internal/auth"
)

// authCompletePath is where a popup sign-in lands. The page tells the opener
// the result and closes itself so the converter tab keeps its files and settings.
const authCompletePath = "/auth/complete"

// loginTemplate is a small standalone page. The SPA is deliberately not used:
// the page must load before the API is authorized and must never depend on the
// JavaScript bundle or on a session.
var loginTemplate = template.Must(template.New("login").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Sign in · FireConverter</title>
  <style>
    :root { color-scheme: light dark; }
    * { box-sizing: border-box; }
    body { margin: 0; min-height: 100vh; display: grid; place-items: center; padding: 1.5rem;
      font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
      background: #f5f5f4; color: #1c1917; }
    main { width: 100%; max-width: 24rem; background: #fff; border: 1px solid #e7e5e4;
      border-radius: 0.9rem; padding: 1.75rem; box-shadow: 0 10px 30px rgba(0,0,0,.06); }
    .brand { display: inline-block; margin-bottom: 1.1rem; font-weight: 700; color: inherit;
      text-decoration: none; letter-spacing: -.01em; }
    h1 { margin: 0 0 .4rem; font-size: 1.25rem; line-height: 1.25; }
    .muted { margin: 0 0 1.25rem; color: #78716c; font-size: .875rem; line-height: 1.5; }
    .error { margin: 0 0 1rem; padding: .65rem .8rem; border-radius: .5rem; background: #fef2f2;
      color: #b91c1c; font-size: .875rem; }
    label { display: block; margin-bottom: .9rem; font-size: .875rem; font-weight: 600; }
    input { display: block; width: 100%; margin-top: .35rem; padding: .62rem .7rem; font: inherit;
      border: 1px solid #d6d3d1; border-radius: .5rem; background: #fff; color: inherit; }
    input:focus { outline: 2px solid #f97316; outline-offset: 1px; border-color: transparent; }
    button { width: 100%; margin-top: .35rem; padding: .7rem .9rem; font: inherit; font-weight: 600;
      color: #fff; background: #ea580c; border: 0; border-radius: .5rem; cursor: pointer; }
    button:hover { background: #c2410c; }
    .footer { margin: 1.1rem 0 0; text-align: center; font-size: .8125rem; }
    .footer a { color: #78716c; }
    .g-recaptcha { margin: .2rem 0 1rem; }
    @media (prefers-color-scheme: dark) {
      body { background: #0c0a09; color: #fafaf9; }
      main { background: #1c1917; border-color: #292524; box-shadow: none; }
      .muted, .footer a { color: #a8a29e; }
      input { background: #0c0a09; border-color: #44403c; }
      .error { background: #450a0a; color: #fecaca; }
    }
  </style>
  {{if .ShowCaptcha}}<script src="https://www.google.com/recaptcha/api.js" async defer></script>{{end}}
</head>
<body>
  <main>
    <a class="brand" href="/">FireConverter</a>
    <h1>Sign in to use server conversion</h1>
    <p class="muted">On-device conversion keeps working without an account. Sign in to upload video to this server.</p>
    {{if .Error}}<p class="error" role="alert">{{.Error}}</p>{{end}}
    {{if .AccountForm}}
    <form method="post" action="/api/auth/account/login">
      <input type="hidden" name="next" value="{{.Next}}">
      <label>E-mail or login
        <input name="login" value="{{.Login}}" autocomplete="username" autocapitalize="none" spellcheck="false" required autofocus>
      </label>
      <label>Password
        <input type="password" name="password" autocomplete="current-password" required>
      </label>
      {{if .ShowCaptcha}}<div class="g-recaptcha" data-sitekey="{{.SiteKey}}"></div>{{end}}
      <button type="submit">Sign in</button>
    </form>
    {{else}}
    <p class="footer"><a href="/login?next={{.Next}}">Try again</a></p>
    {{end}}
    {{if .Popup}}
    <p class="footer"><a href="{{.CompletePath}}?canceled=1">Cancel sign-in</a></p>
    {{else}}
    <p class="footer"><a href="/">Continue without signing in</a></p>
    {{end}}
  </main>
</body>
</html>`))

// authCompleteTemplate is the lightweight popup landing page. It uses an
// external script so the strict Content-Security-Policy still forbids inline JS.
var authCompleteTemplate = template.Must(template.New("auth-complete").Parse(`<!doctype html>
<html lang="en">
<head>
  <meta charset="utf-8">
  <meta name="viewport" content="width=device-width, initial-scale=1">
  <title>Sign in · FireConverter</title>
  <style>
    :root { color-scheme: light dark; }
    body { margin: 0; min-height: 100vh; display: grid; place-items: center; padding: 1.5rem;
      font-family: system-ui, -apple-system, "Segoe UI", Roboto, sans-serif;
      background: #f5f5f4; color: #1c1917; }
    main { width: 100%; max-width: 24rem; background: #fff; border: 1px solid #e7e5e4;
      border-radius: 0.9rem; padding: 1.75rem; text-align: center; box-shadow: 0 10px 30px rgba(0,0,0,.06); }
    h1 { margin: 0 0 .5rem; font-size: 1.25rem; }
    p { margin: 0; color: #78716c; font-size: .875rem; line-height: 1.5; }
    a { color: #ea580c; }
    @media (prefers-color-scheme: dark) {
      body { background: #0c0a09; color: #fafaf9; }
      main { background: #1c1917; border-color: #292524; box-shadow: none; }
      p { color: #a8a29e; }
    }
  </style>
</head>
<body>
  <main>
    {{if .Canceled}}
    <h1>Sign-in canceled</h1>
    {{else}}
    <h1>You are signed in</h1>
    {{end}}
    <p id="fallback" hidden>You can close this window and return to FireConverter. <a href="/">Back to FireConverter</a></p>
  </main>
  <script src="/auth/complete.js"></script>
</body>
</html>`))

// authCompleteScript asks the opener to refresh its auth state and closes the
// popup. If the browser prevents closing, a short fallback text is revealed.
const authCompleteScript = `(function () {
  var canceled = window.location.search.indexOf("canceled=") !== -1;
  try {
    if (!canceled && window.opener && !window.opener.closed) {
      window.opener.postMessage({ type: "fireconverter-auth-complete" }, window.location.origin);
    }
  } catch (error) {}
  window.close();
  window.setTimeout(function () {
    var fallback = document.getElementById("fallback");
    if (fallback) fallback.hidden = false;
  }, 250);
})();`

type loginPageData struct {
	Next         string
	Login        string
	Error        string
	ShowCaptcha  bool
	SiteKey      string
	AccountForm  bool
	Popup        bool
	CompletePath string
}

// withCaptcha fills the fields the template needs without duplicating the
// method-specific data at every call site.
func (s *Server) withCaptcha(data loginPageData) loginPageData {
	data.ShowCaptcha = s.auth.RecaptchaEnabled()
	data.SiteKey = s.auth.RecaptchaSiteKey()
	data.AccountForm = s.auth.Method() == "account"
	data.Popup = data.Next == authCompletePath
	data.CompletePath = authCompletePath
	return data
}

// handleLoginPage renders the account form or starts the Keycloak redirect.
func (s *Server) handleLoginPage(w http.ResponseWriter, r *http.Request) {
	next := auth.SafeReturnTo(r.URL.Query().Get("next"))
	if !s.auth.Enabled() {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}
	if _, ok := s.auth.Session(r); ok {
		http.Redirect(w, r, next, http.StatusFound)
		return
	}

	switch s.auth.Method() {
	case "account":
		s.renderLogin(w, r, loginPageData{Next: next}, http.StatusOK)
	case "keycloak":
		authorizeURL, state, err := s.auth.StartKeycloak(next)
		if err != nil {
			http.Error(w, "the authentication flow could not start", http.StatusInternalServerError)
			return
		}
		s.setStateCookie(w, r, state)
		http.Redirect(w, r, authorizeURL, http.StatusFound)
	default:
		http.Redirect(w, r, next, http.StatusFound)
	}
}

func (s *Server) renderLogin(w http.ResponseWriter, r *http.Request, data loginPageData, status int) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = loginTemplate.Execute(w, s.withCaptcha(data))
}

// handleAccountLogin validates the form and returns to the original page.
func (s *Server) handleAccountLogin(w http.ResponseWriter, r *http.Request) {
	if s.auth.Method() != "account" {
		writeError(w, http.StatusNotFound, "not_found", "account login is not enabled")
		return
	}
	if err := r.ParseForm(); err != nil {
		writeError(w, http.StatusBadRequest, "validation", "the login form is incomplete")
		return
	}
	next := auth.SafeReturnTo(r.PostFormValue("next"))
	login := strings.TrimSpace(r.PostFormValue("login"))
	password := r.PostFormValue("password")
	captcha := r.PostFormValue("g-recaptcha-response")

	token, session, err := s.auth.LoginAccount(r.Context(), login, password, captcha, clientIP(r, s.cfg.TrustProxy))
	if err != nil {
		message := "Invalid login or password."
		if errors.Is(err, auth.ErrCaptcha) {
			message = "The captcha could not be verified. Try again."
		}
		s.renderLogin(w, r, loginPageData{Next: next, Login: login, Error: message}, http.StatusUnauthorized)
		return
	}
	s.setSessionCookie(w, r, token, session.ExpiresAt)
	http.Redirect(w, r, next, http.StatusSeeOther)
}

// handleKeycloakCallback finishes the OIDC authorization-code flow.
func (s *Server) handleKeycloakCallback(w http.ResponseWriter, r *http.Request) {
	if s.auth.Method() != "keycloak" {
		writeError(w, http.StatusNotFound, "not_found", "keycloak login is not enabled")
		return
	}
	query := r.URL.Query()
	// A post-logout redirect comes back through this registered URI with only
	// the safe return path in state; there is no authorization code to exchange.
	if query.Get("code") == "" && query.Get("error") == "" && query.Get("state") != "" {
		http.Redirect(w, r, auth.SafeReturnTo(query.Get("state")), http.StatusSeeOther)
		return
	}
	state := query.Get("state")
	stateCookie, cookieErr := r.Cookie(auth.StateCookie)
	if cookieErr != nil || stateCookie.Value == "" || stateCookie.Value != state {
		s.clearStateCookie(w, r)
		s.renderLogin(w, r, loginPageData{
			Next:  "/",
			Error: "The sign-in response does not belong to this browser. Start again.",
		}, http.StatusBadRequest)
		return
	}
	s.clearStateCookie(w, r)
	if providerError := query.Get("error"); providerError != "" {
		s.renderLogin(w, r, loginPageData{Next: "/", Error: "The identity provider rejected the sign-in."}, http.StatusUnauthorized)
		return
	}

	token, session, next, err := s.auth.CompleteKeycloak(r.Context(), query.Get("code"), state)
	if err != nil {
		message := "Sign-in failed. Try again."
		if errors.Is(err, auth.ErrForbidden) {
			message = "This account is not allowed to use server conversion."
		}
		s.renderLogin(w, r, loginPageData{Next: next, Error: message}, http.StatusUnauthorized)
		return
	}
	s.setSessionCookie(w, r, token, session.ExpiresAt)
	http.Redirect(w, r, auth.SafeReturnTo(next), http.StatusSeeOther)
}

// handleAuthSession tells the SPA whether server conversion needs a login.
func (s *Server) handleAuthSession(w http.ResponseWriter, r *http.Request) {
	session, ok := s.auth.Session(r)
	payload := map[string]any{
		"enabled":       s.auth.Enabled(),
		"method":        s.auth.Method(),
		"authenticated": ok,
	}
	if ok {
		payload["user"] = session.User
	}
	writeJSON(w, http.StatusOK, payload)
}

// handleLogout clears the session cookie. POST only clears the local session.
// GET also ends the Keycloak SSO session before returning to the requested page.
func (s *Server) handleLogout(w http.ResponseWriter, r *http.Request) {
	session, _ := s.auth.Session(r)
	if cookie, err := r.Cookie(auth.SessionCookie); err == nil {
		s.auth.Logout(cookie.Value)
	}
	s.clearSessionCookie(w, r)
	if r.Method == http.MethodGet {
		next := auth.SafeReturnTo(r.URL.Query().Get("next"))
		if s.auth.Method() == "keycloak" {
			if target, err := s.auth.LogoutURL(session.IDToken, next); err == nil {
				http.Redirect(w, r, target, http.StatusSeeOther)
				return
			}
		}
		http.Redirect(w, r, next, http.StatusSeeOther)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// handleAuthComplete renders the popup landing page after a successful or
// canceled sign-in.
func (s *Server) handleAuthComplete(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = authCompleteTemplate.Execute(w, map[string]bool{
		"Canceled": r.URL.Query().Get("canceled") != "",
	})
}

// handleAuthCompleteScript serves the external script used by the popup landing
// page without weakening the Content-Security-Policy for inline scripts.
func (s *Server) handleAuthCompleteScript(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/javascript; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(authCompleteScript))
}

func (s *Server) setSessionCookie(w http.ResponseWriter, r *http.Request, token string, expires time.Time) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    token,
		Path:     "/",
		Expires:  expires,
		MaxAge:   int(time.Until(expires).Seconds()),
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearSessionCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.SessionCookie,
		Value:    "",
		Path:     "/",
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) setStateCookie(w http.ResponseWriter, r *http.Request, state string) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookie,
		Value:    state,
		Path:     "/api/auth/callback",
		Expires:  time.Now().Add(10 * time.Minute),
		MaxAge:   600,
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) clearStateCookie(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.StateCookie,
		Value:    "",
		Path:     "/api/auth/callback",
		Expires:  time.Unix(1, 0),
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   s.cookieSecure(r),
		SameSite: http.SameSiteLaxMode,
	})
}

func (s *Server) cookieSecure(r *http.Request) bool {
	if strings.HasPrefix(strings.ToLower(s.cfg.AppURL), "https://") {
		return true
	}
	if r.TLS != nil {
		return true
	}
	return s.cfg.TrustProxy && strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}
