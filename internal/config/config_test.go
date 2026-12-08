package config

import "testing"

func TestValidateAuth(t *testing.T) {
	validAccount := &Config{
		AuthMethod:      AuthAccount,
		AccountLogin:    "admin@example.com",
		AccountPassword: "a-long-enough-password",
	}
	if err := validateAuth(validAccount); err != nil {
		t.Fatalf("valid account config rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(*Config)
	}{
		{name: "short password", mutate: func(c *Config) { c.AccountPassword = "short" }},
		{name: "password equals login", mutate: func(c *Config) { c.AccountPassword = c.AccountLogin }},
		{name: "known default", mutate: func(c *Config) { c.AccountPassword = "password1234" }},
		{name: "captcha half configured", mutate: func(c *Config) { c.RecaptchaClientID = "key" }},
	}
	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			cfg := *validAccount
			test.mutate(&cfg)
			if err := validateAuth(&cfg); err == nil {
				t.Fatal("validateAuth accepted an invalid account config")
			}
		})
	}

	keycloak := &Config{
		AuthMethod:          AuthKeycloak,
		KeycloakBaseURL:     "https://sso.example.com",
		KeycloakRealm:       "realm",
		KeycloakClientID:    "client",
		KeycloakRedirectURI: "https://convert.example.com/api/auth/callback",
	}
	if err := validateAuth(keycloak); err == nil {
		t.Fatal("validateAuth accepted a Keycloak config without a client secret")
	}
	keycloak.KeycloakClientSecret = "secret"
	if err := validateAuth(keycloak); err != nil {
		t.Fatalf("valid Keycloak config rejected: %v", err)
	}
}
