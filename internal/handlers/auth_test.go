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
