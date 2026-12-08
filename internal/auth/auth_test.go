package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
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
		"":                       "/",
		"convert":                "/",
		"//evil.example":         "/",
		"https://evil.example":   "/",
		"/login?next=/convert":   "/",
		"/\\evil.example":        "/",
		"/%5cevil.example":       "/",
		"/%0d%0aLocation:evil":   "/",
	}
	for input, want := range cases {
		if got := SafeReturnTo(input); got != want {
			t.Errorf("SafeReturnTo(%q) = %q, want %q", input, got, want)
		}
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
