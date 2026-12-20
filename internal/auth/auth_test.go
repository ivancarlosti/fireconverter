package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	neturl "net/url"
	"testing"
	"time"

	"github.com/ivancarlosti/fireconverter/internal/config"
)

func TestAllowed(t *testing.T) {
	cases := []struct {
		name     string
		accounts []string
		email    string
		want     bool
	}{
		{name: "empty list allows any", accounts: nil, email: "anyone@example.com", want: true},
		{name: "exact address", accounts: []string{"Admin@Example.com"}, email: "admin@example.com", want: true},
		{name: "other address", accounts: []string{"admin@example.com"}, email: "other@example.com", want: false},
		{name: "at domain", accounts: []string{"@company.com"}, email: "ana@company.com", want: true},
		{name: "at domain rejects subdomain", accounts: []string{"@company.com"}, email: "ana@eu.company.com", want: false},
		{name: "bare domain", accounts: []string{"company.com.uy"}, email: "ana@company.com.uy", want: true},
		{name: "bare domain rejects other", accounts: []string{"company.com.uy"}, email: "ana@other.com.uy", want: false},
		{name: "whitespace", accounts: []string{" @company.com "}, email: "ana@company.com", want: true},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			if got := Allowed(test.accounts, test.email); got != test.want {
				t.Fatalf("Allowed(%v, %q) = %v, want %v", test.accounts, test.email, got, test.want)
			}
		})
	}
}

func TestSafeReturnTo(t *testing.T) {
	cases := map[string]string{
		"/":                      "/",
		"/convert?file=1#result": "/convert?file=1#result",
		" /convert ":             "/convert",
		"":                       "/",
		"convert":                "/",
		"//evil.example":         "/",
		"///evil.example":        "/",
		"https://evil.example":   "/",
		"javascript:alert(1)":    "/",
		"/login?next=/convert":   "/",
		"/\\evil.example":        "/",
		"/%5cevil.example":       "/",
		"/%2f%2fevil.example":    "/",
		"/%0d%0aLocation:evil":   "/",
		"/con\r\nvert":           "/",
		"/con\tvert":             "/",
	}
	for input, want := range cases {
		if got := SafeReturnTo(input); got != want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", input, got, want)
		}
	}
}

func TestIsLocalURL(t *testing.T) {
	allowed := []string{"/", "/convert?file=1#result", "/jobs/abc"}
	for _, input := range allowed {
		if !IsLocalURL(input) {
			t.Errorf("IsLocalURL(%q) = false, want true", input)
		}
	}
	rejected := []string{
		"",
		"convert",
		"//evil.example",
		"/\\evil.example",
		"/%5cevil.example",
		"https://evil.example",
		"/login",
		"/convert\n",
	}
	for _, input := range rejected {
		if IsLocalURL(input) {
			t.Errorf("IsLocalURL(%q) = true, want false", input)
		}
	}
}

func TestLogoutURLEndsKeycloakSession(t *testing.T) {
	manager := New(&config.Config{
		AuthMethod:          config.AuthKeycloak,
		KeycloakBaseURL:     "https://sso.example.com",
		KeycloakRealm:       "realm",
		KeycloakClientID:    "client",
		KeycloakRedirectURI: "https://convert.example.com/api/auth/callback",
	})

	target, err := manager.LogoutURL("id-token-value", "/convert?file=1")
	if err != nil {
		t.Fatalf("LogoutURL: %v", err)
	}
	parsed, err := neturl.Parse(target)
	if err != nil {
		t.Fatalf("parse LogoutURL: %v", err)
	}
	if parsed.Path != "/realms/realm/protocol/openid-connect/logout" {
		t.Fatalf("logout path = %q", parsed.Path)
	}
	query := parsed.Query()
	if query.Get("id_token_hint") != "id-token-value" {
		t.Errorf("id_token_hint = %q", query.Get("id_token_hint"))
	}
	if query.Get("client_id") != "client" {
		t.Errorf("client_id = %q", query.Get("client_id"))
	}
	if query.Get("post_logout_redirect_uri") != "https://convert.example.com/api/auth/callback" {
		t.Errorf("post_logout_redirect_uri = %q", query.Get("post_logout_redirect_uri"))
	}
	if query.Get("state") != "/convert?file=1" {
		t.Errorf("state = %q", query.Get("state"))
	}

	target, err = manager.LogoutURL("", "https://evil.example")
	if err != nil {
		t.Fatalf("LogoutURL unsafe return: %v", err)
	}
	parsed, _ = neturl.Parse(target)
	if got := parsed.Query().Get("state"); got != "/" {
		t.Fatalf("unsafe state = %q, want /", got)
	}
}

func TestAccountLoginCreatesSession(t *testing.T) {
	manager := New(&config.Config{
		AuthMethod:      config.AuthAccount,
		AuthSessionTTL:  time.Hour,
		AccountLogin:    "admin@example.com",
		AccountPassword: "a-long-enough-password",
	})

	if _, _, err := manager.LoginAccount(context.Background(), "admin@example.com", "wrong", "", ""); err != ErrInvalidCredentials {
		t.Fatalf("wrong password error = %v, want ErrInvalidCredentials", err)
	}

	token, session, err := manager.LoginAccount(context.Background(), "ADMIN@example.com", "a-long-enough-password", "", "")
	if err != nil {
		t.Fatalf("login: %v", err)
	}
	if token == "" || session.User != "admin@example.com" {
		t.Fatalf("token = %q, user = %q", token, session.User)
	}

	request := httptest.NewRequest(http.MethodGet, "/", nil)
	request.AddCookie(&http.Cookie{Name: SessionCookie, Value: token})
	got, ok := manager.Session(request)
	if !ok || got.User != session.User {
		t.Fatalf("Session() = %+v, %v", got, ok)
	}

	manager.Logout(token)
	if _, ok := manager.Session(request); ok {
		t.Fatal("Session() still valid after Logout")
	}
}
