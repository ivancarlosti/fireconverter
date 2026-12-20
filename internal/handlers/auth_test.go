package handlers

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ivancarlosti/fireconverter/internal/config"
)

func newAuthServer() *Server {
	return New(&config.Config{
		AppPort:           3000,
		AppURL:            "http://localhost:3000",
		WorkDir:           "/tmp/fireconverter-test",
		LogLevel:          "error",
		MaxUploadBytes:    1024 * 1024,
		JobTTL:            time.Hour,
		JobRetention:      time.Hour,
		AuthMethod:        config.AuthAccount,
		AccountLogin:      "admin@example.com",
		AccountPassword:   "a-long-enough-password",
		AuthSessionTTL:    time.Hour,
		MaxConcurrentJobs: 1,
		MaxJobsPerIP:      1,
	}, nil, nil)
}

func TestJobAPIRefusesAnonymousRequest(t *testing.T) {
	handler := newAuthServer().Handler()
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/api/jobs", nil))

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}
	var body struct {
		Code string `json:"code"`
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), &body); err != nil || body.Code != "unauthorized" {
		t.Fatalf("body = %s, want unauthorized", recorder.Body.String())
	}
}

func TestAccountLoginSetsSessionAndReturnsToNext(t *testing.T) {
	handler := newAuthServer().Handler()
	form := url.Values{
		"login":    {"admin@example.com"},
		"password": {"a-long-enough-password"},
		"next":     {"/convert?file=1"},
	}
	request := httptest.NewRequest(http.MethodPost, "/api/auth/account/login", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d (body %s)", recorder.Code, http.StatusSeeOther, recorder.Body.String())
	}
	if location := recorder.Header().Get("Location"); location != "/convert?file=1" {
		t.Fatalf("Location = %q", location)
	}
	cookies := recorder.Result().Cookies()
	if len(cookies) == 0 || cookies[0].Name != "fireconverter_session" || !cookies[0].HttpOnly {
		t.Fatalf("cookies = %+v, want an HttpOnly session cookie", cookies)
	}

	sessionRequest := httptest.NewRequest(http.MethodGet, "/api/auth/session", nil)
	sessionRequest.AddCookie(cookies[0])
	sessionRecorder := httptest.NewRecorder()
	handler.ServeHTTP(sessionRecorder, sessionRequest)
	var payload struct {
		Authenticated bool   `json:"authenticated"`
		User          string `json:"user"`
	}
	if err := json.Unmarshal(sessionRecorder.Body.Bytes(), &payload); err != nil {
		t.Fatalf("session JSON: %v", err)
	}
	if !payload.Authenticated || payload.User != "admin@example.com" {
		t.Fatalf("session payload = %+v", payload)
	}
}

func TestLogoutGETRedirectsToNextAndClearsCookie(t *testing.T) {
	handler := newAuthServer().Handler()
	request := httptest.NewRequest(http.MethodGet, "/api/auth/logout?next=/convert", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusSeeOther)
	}
	if location := recorder.Header().Get("Location"); location != "/convert" {
		t.Fatalf("Location = %q", location)
	}
	var cleared bool
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "fireconverter_session" && cookie.MaxAge < 0 {
			cleared = true
		}
	}
	if !cleared {
		t.Fatal("the session cookie was not cleared")
	}
}

func TestLogoutGETKeycloakEndsSSOSession(t *testing.T) {
	server := New(&config.Config{
		AppURL:              "http://localhost:3000",
		WorkDir:             "/tmp/fireconverter-test",
		LogLevel:            "error",
		AuthMethod:          config.AuthKeycloak,
		KeycloakBaseURL:     "https://sso.example.com",
		KeycloakRealm:       "realm",
		KeycloakClientID:    "client",
		KeycloakRedirectURI: "http://localhost:3000/api/auth/callback",
		AuthSessionTTL:      time.Hour,
		MaxConcurrentJobs:   1,
		MaxJobsPerIP:        1,
	}, nil, nil)
	request := httptest.NewRequest(http.MethodGet, "/api/auth/logout?next=/convert", nil)
	recorder := httptest.NewRecorder()
	server.Handler().ServeHTTP(recorder, request)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusSeeOther)
	}
	location := recorder.Header().Get("Location")
	parsed, err := url.Parse(location)
	if err != nil {
		t.Fatalf("Location %q: %v", location, err)
	}
	if parsed.Host != "sso.example.com" || parsed.Path != "/realms/realm/protocol/openid-connect/logout" {
		t.Fatalf("logout Location = %q", location)
	}
	query := parsed.Query()
	if query.Get("client_id") != "client" || query.Get("state") != "/convert" {
		t.Fatalf("logout query = %v", query)
	}
	if query.Get("post_logout_redirect_uri") != "http://localhost:3000/api/auth/callback" {
		t.Fatalf("post_logout_redirect_uri = %q", query.Get("post_logout_redirect_uri"))
	}
}

func TestKeycloakCallbackPostLogoutReturnsToSafePage(t *testing.T) {
	server := New(&config.Config{
		AuthMethod: config.AuthKeycloak,
	}, nil, nil)
	request := httptest.NewRequest(http.MethodGet, "/api/auth/callback?state=%2Fconvert%3Ffile%3D1", nil)
	recorder := httptest.NewRecorder()
	server.handleKeycloakCallback(recorder, request)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusSeeOther)
	}
	if location := recorder.Header().Get("Location"); location != "/convert?file=1" {
		t.Fatalf("Location = %q", location)
	}
}

func TestLogoutGETRejectsExternalNext(t *testing.T) {
	handler := newAuthServer().Handler()
	request := httptest.NewRequest(http.MethodGet, "/api/auth/logout?next=//evil.example", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusSeeOther)
	}
	if location := recorder.Header().Get("Location"); location != "/" {
		t.Fatalf("Location = %q, want /", location)
	}
}

func TestKeycloakCallbackPostLogoutRejectsExternalState(t *testing.T) {
	server := New(&config.Config{
		AuthMethod: config.AuthKeycloak,
	}, nil, nil)
	request := httptest.NewRequest(http.MethodGet, "/api/auth/callback?state=%2F%2Fevil.example", nil)
	recorder := httptest.NewRecorder()
	server.handleKeycloakCallback(recorder, request)

	if recorder.Code != http.StatusSeeOther {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusSeeOther)
	}
	if location := recorder.Header().Get("Location"); location != "/" {
		t.Fatalf("Location = %q, want /", location)
	}
}

func TestLoginPageRejectsExternalNext(t *testing.T) {
	handler := New(&config.Config{AuthMethod: config.AuthNone}, nil, nil).Handler()
	request := httptest.NewRequest(http.MethodGet, "/login?next=//evil.example", nil)
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusFound {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusFound)
	}
	if location := recorder.Header().Get("Location"); location != "/" {
		t.Fatalf("Location = %q, want /", location)
	}
}

func TestAccountLoginRejectsWrongPassword(t *testing.T) {
	handler := newAuthServer().Handler()
	form := url.Values{"login": {"admin@example.com"}, "password": {"not-the-password"}}
	request := httptest.NewRequest(http.MethodPost, "/api/auth/account/login", strings.NewReader(form.Encode()))
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	recorder := httptest.NewRecorder()
	handler.ServeHTTP(recorder, request)

	if recorder.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want %d", recorder.Code, http.StatusUnauthorized)
	}
	for _, cookie := range recorder.Result().Cookies() {
		if cookie.Name == "fireconverter_session" && cookie.Value != "" {
			t.Fatal("a session cookie was issued for a wrong password")
		}
	}
}
