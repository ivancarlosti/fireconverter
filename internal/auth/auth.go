// Package auth implements the optional login in front of server conversion.
//
// The default method is "none": local conversion never needs an account and the
// job API stays open. "account" compares a single login/password pair from the
// environment and optionally verifies reCAPTCHA. "keycloak" runs the OIDC
// authorization-code flow against Keycloak and keeps an allow-list of e-mails
// and domains. Sessions are opaque random tokens kept in memory and delivered
// in an HttpOnly cookie; no token is ever exposed to JavaScript.
package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ivancarlosti/fireconverter/internal/config"
)

const (
	// SessionCookie is the HttpOnly cookie holding the opaque session token.
	SessionCookie = "fireconverter_session"
	// StateCookie binds an OIDC callback to the browser that started the flow.
	StateCookie = "fireconverter_oidc_state"

	sessionTokenBytes = 32
	stateTokenBytes   = 32
	stateTTL          = 10 * time.Minute
	jwksTTL           = 10 * time.Minute
	clockSkew         = 60 * time.Second
)

// Errors the HTTP layer maps to stable codes.
var (
	ErrInvalidCredentials = errors.New("invalid login or password")
	ErrCaptcha            = errors.New("captcha verification failed")
	ErrForbidden          = errors.New("this account is not allowed")
	ErrInvalidState       = errors.New("invalid authentication state")
	ErrAuthFailed         = errors.New("the identity provider rejected the login")
	ErrUnauthorized       = errors.New("authentication required")
)

// Session is one signed-in browser. IDToken is only needed for RP-initiated
// logout at Keycloak and never leaves the server except in that redirect.
type Session struct {
	User      string
	IDToken   string
	ExpiresAt time.Time
}

type flowState struct {
	Nonce     string
	ReturnTo  string
	ExpiresAt time.Time
}

// Manager owns sessions, OIDC state and the cached Keycloak signing keys.
type Manager struct {
	cfg    *config.Config
	client *http.Client

	mu          sync.Mutex
	sessions    map[string]Session
	states      map[string]flowState
	keys        map[string]*rsa.PublicKey
	keysFetched time.Time
}

// New builds the authentication manager for the configured method.
func New(cfg *config.Config) *Manager {
	return &Manager{
		cfg:      cfg,
		client:   &http.Client{Timeout: 15 * time.Second},
		sessions: make(map[string]Session),
		states:   make(map[string]flowState),
		keys:     make(map[string]*rsa.PublicKey),
	}
}

// Enabled reports whether server conversion requires a login.
func (m *Manager) Enabled() bool {
	if m == nil || m.cfg == nil {
		return false
	}
	return m.cfg.AuthMethod != "" && m.cfg.AuthMethod != config.AuthNone
}

// Method is the configured AUTH_METHOD value.
func (m *Manager) Method() string {
	if m == nil || m.cfg == nil || m.cfg.AuthMethod == "" {
		return config.AuthNone
	}
	return m.cfg.AuthMethod
}

// RecaptchaEnabled reports whether the account form needs a captcha.
func (m *Manager) RecaptchaEnabled() bool {
	return m != nil && m.cfg != nil && m.cfg.RecaptchaClientID != "" && m.cfg.RecaptchaClientSecret != ""
}

// RecaptchaSiteKey is the public key embedded in the login form.
func (m *Manager) RecaptchaSiteKey() string {
	if m == nil || m.cfg == nil {
		return ""
	}
	return m.cfg.RecaptchaClientID
}

// SessionTTL is the lifetime of a new session.
func (m *Manager) SessionTTL() time.Duration {
	if m == nil || m.cfg == nil || m.cfg.AuthSessionTTL <= 0 {
		return 24 * time.Hour
	}
	return m.cfg.AuthSessionTTL
}

// Session returns the signed-in session of a request, if any.
func (m *Manager) Session(r *http.Request) (Session, bool) {
	if !m.Enabled() || r == nil {
		return Session{}, false
	}
	cookie, err := r.Cookie(SessionCookie)
	if err != nil || cookie.Value == "" {
		return Session{}, false
	}
	now := time.Now()
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[cookie.Value]
	if !ok {
		return Session{}, false
	}
	if !session.ExpiresAt.After(now) {
		delete(m.sessions, cookie.Value)
		return Session{}, false
	}
	return session, true
}

// Logout forgets a session token.
func (m *Manager) Logout(token string) {
	if token == "" {
		return
	}
	m.mu.Lock()
	delete(m.sessions, token)
	m.mu.Unlock()
}

// LoginAccount validates the single account pair and optional reCAPTCHA.
func (m *Manager) LoginAccount(ctx context.Context, login, password, captcha, clientIP string) (string, Session, error) {
	if m == nil || m.cfg == nil || m.cfg.AuthMethod != config.AuthAccount {
		return "", Session{}, ErrAuthFailed
	}
	// Compare both values in constant time, and with equal lengths for the
	// login so the comparison does not short-circuit on the first byte.
	loginOK := subtle.ConstantTimeCompare(
		[]byte(strings.ToLower(strings.TrimSpace(login))),
		[]byte(strings.ToLower(strings.TrimSpace(m.cfg.AccountLogin))),
	)
	passwordOK := subtle.ConstantTimeCompare([]byte(password), []byte(m.cfg.AccountPassword))
	if loginOK != 1 || passwordOK != 1 {
		return "", Session{}, ErrInvalidCredentials
	}
	if m.RecaptchaEnabled() {
		if err := m.verifyRecaptcha(ctx, captcha, clientIP); err != nil {
			return "", Session{}, err
		}
	}
	token, session, err := m.newSession(m.cfg.AccountLogin, "")
	if err != nil {
		return "", Session{}, err
	}
	return token, session, nil
}

func (m *Manager) verifyRecaptcha(ctx context.Context, token, clientIP string) error {
	if strings.TrimSpace(token) == "" {
		return ErrCaptcha
	}
	form := url.Values{
		"secret":   {m.cfg.RecaptchaClientSecret},
		"response": {token},
	}
	if clientIP != "" {
		form.Set("remoteip", clientIP)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		"https://www.google.com/recaptcha/api/siteverify", strings.NewReader(form.Encode()))
	if err != nil {
		return ErrCaptcha
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := m.client.Do(request)
	if err != nil {
		return ErrCaptcha
	}
	defer response.Body.Close()
	var result struct {
		Success bool `json:"success"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 1<<20)).Decode(&result); err != nil {
		return ErrCaptcha
	}
	if !result.Success {
		return ErrCaptcha
	}
	return nil
}

func (m *Manager) newSession(user, idToken string) (string, Session, error) {
	token, err := randomToken(sessionTokenBytes)
	if err != nil {
		return "", Session{}, err
	}
	session := Session{
		User:      user,
		IDToken:   idToken,
		ExpiresAt: time.Now().Add(m.SessionTTL()),
	}
	now := time.Now()
	m.mu.Lock()
	for key, candidate := range m.sessions {
		if !candidate.ExpiresAt.After(now) {
			delete(m.sessions, key)
		}
	}
	m.sessions[token] = session
	m.mu.Unlock()
	return token, session, nil
}

// StartKeycloak builds the authorization URL and returns the state value the
// caller must store in StateCookie.
func (m *Manager) StartKeycloak(returnTo string) (string, string, error) {
	if m == nil || m.cfg == nil || m.cfg.AuthMethod != config.AuthKeycloak {
		return "", "", ErrAuthFailed
	}
	state, err := randomToken(stateTokenBytes)
	if err != nil {
		return "", "", err
	}
	nonce, err := randomToken(stateTokenBytes)
	if err != nil {
		return "", "", err
	}
	now := time.Now()
	m.mu.Lock()
	for key, candidate := range m.states {
		if !candidate.ExpiresAt.After(now) {
			delete(m.states, key)
		}
	}
	m.states[state] = flowState{
		Nonce:     nonce,
		ReturnTo:  SafeReturnTo(returnTo),
		ExpiresAt: now.Add(stateTTL),
	}
	m.mu.Unlock()

	query := url.Values{
		"client_id":     {m.cfg.KeycloakClientID},
		"redirect_uri":  {m.cfg.KeycloakRedirectURI},
		"response_type": {"code"},
		"scope":         {"openid email profile"},
		"state":         {state},
		"nonce":         {nonce},
	}
	return m.keycloakEndpoint("auth") + "?" + query.Encode(), state, nil
}

// CompleteKeycloak exchanges the code, validates the ID token and opens a
// session when the e-mail passes the allow-list. It returns the original path.
func (m *Manager) CompleteKeycloak(ctx context.Context, code, state string) (string, Session, string, error) {
	if m == nil || m.cfg == nil || m.cfg.AuthMethod != config.AuthKeycloak {
		return "", Session{}, "/", ErrAuthFailed
	}
	if code == "" || state == "" {
		return "", Session{}, "/", ErrInvalidState
	}

	m.mu.Lock()
	flow, ok := m.states[state]
	delete(m.states, state)
	m.mu.Unlock()
	if !ok || !flow.ExpiresAt.After(time.Now()) {
		return "", Session{}, "/", ErrInvalidState
	}

	tokenResponse, err := m.exchangeCode(ctx, code)
	if err != nil {
		return "", Session{}, flow.ReturnTo, err
	}
	claims, err := m.verifyIDToken(ctx, tokenResponse.IDToken, flow.Nonce)
	if err != nil {
		return "", Session{}, flow.ReturnTo, err
	}
	user := claims.Email
	if user == "" {
		user = claims.PreferredUsername
	}
	if user == "" {
		user = claims.Subject
	}
	if user == "" || !Allowed(m.cfg.KeycloakAccounts, user) {
		return "", Session{}, flow.ReturnTo, ErrForbidden
	}
	token, session, err := m.newSession(user, tokenResponse.IDToken)
	if err != nil {
		return "", Session{}, flow.ReturnTo, err
	}
	return token, session, flow.ReturnTo, nil
}

// LogoutURL builds the Keycloak RP-initiated logout URL. The end-session
// endpoint closes the Keycloak SSO session so the next sign-in can pick a
// different account. It redirects back through the registered callback URI
// with the safe return path in state.
func (m *Manager) LogoutURL(idToken, returnTo string) (string, error) {
	if m == nil || m.cfg == nil || m.cfg.AuthMethod != config.AuthKeycloak {
		return "", ErrAuthFailed
	}
	query := url.Values{
		"client_id": {m.cfg.KeycloakClientID},
	}
	if idToken != "" {
		query.Set("id_token_hint", idToken)
	}
	if m.cfg.KeycloakRedirectURI != "" {
		query.Set("post_logout_redirect_uri", m.cfg.KeycloakRedirectURI)
		query.Set("state", SafeReturnTo(returnTo))
	}
	return m.keycloakEndpoint("logout") + "?" + query.Encode(), nil
}

type tokenResponse struct {
	IDToken          string `json:"id_token"`
	AccessToken      string `json:"access_token"`
	Error            string `json:"error"`
	ErrorDescription string `json:"error_description"`
}

func (m *Manager) exchangeCode(ctx context.Context, code string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"client_id":     {m.cfg.KeycloakClientID},
		"client_secret": {m.cfg.KeycloakClientSecret},
		"code":          {code},
		"redirect_uri":  {m.cfg.KeycloakRedirectURI},
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost,
		m.keycloakEndpoint("token"), strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, ErrAuthFailed
	}
	request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	response, err := m.client.Do(request)
	if err != nil {
		return tokenResponse{}, ErrAuthFailed
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, 2<<20))
	if err != nil {
		return tokenResponse{}, ErrAuthFailed
	}
	var tokens tokenResponse
	if err := json.Unmarshal(body, &tokens); err != nil {
		return tokenResponse{}, ErrAuthFailed
	}
	if response.StatusCode != http.StatusOK || tokens.IDToken == "" {
		return tokenResponse{}, fmt.Errorf("%w: %s", ErrAuthFailed, firstNonEmpty(tokens.ErrorDescription, tokens.Error))
	}
	return tokens, nil
}

func (m *Manager) keycloakEndpoint(name string) string {
	return fmt.Sprintf("%s/realms/%s/protocol/openid-connect/%s",
		strings.TrimRight(m.cfg.KeycloakBaseURL, "/"),
		url.PathEscape(m.cfg.KeycloakRealm),
		name)
}

func (m *Manager) keycloakIssuer() string {
	return fmt.Sprintf("%s/realms/%s",
		strings.TrimRight(m.cfg.KeycloakBaseURL, "/"),
		url.PathEscape(m.cfg.KeycloakRealm))
}

type idClaims struct {
	Issuer            string          `json:"iss"`
	Subject           string          `json:"sub"`
	Audience          json.RawMessage `json:"aud"`
	ExpiresAt         float64         `json:"exp"`
	Nonce             string          `json:"nonce"`
	Email             string          `json:"email"`
	PreferredUsername string          `json:"preferred_username"`
}

func (m *Manager) verifyIDToken(ctx context.Context, rawToken, nonce string) (idClaims, error) {
	parts := strings.Split(rawToken, ".")
	if len(parts) != 3 {
		return idClaims{}, ErrAuthFailed
	}
	headerBytes, err := decodeBase64URL(parts[0])
	if err != nil {
		return idClaims{}, ErrAuthFailed
	}
	var header struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	if err := json.Unmarshal(headerBytes, &header); err != nil || !strings.EqualFold(header.Algorithm, "RS256") {
		return idClaims{}, ErrAuthFailed
	}
	signature, err := decodeBase64URL(parts[2])
	if err != nil {
		return idClaims{}, ErrAuthFailed
	}
	keys, err := m.signingKeys(ctx)
	if err != nil {
		return idClaims{}, err
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	verified := false
	if key, ok := keys[header.KeyID]; ok {
		verified = rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil
	}
	if !verified {
		for _, key := range keys {
			if rsa.VerifyPKCS1v15(key, crypto.SHA256, digest[:], signature) == nil {
				verified = true
				break
			}
		}
	}
	if !verified {
		return idClaims{}, ErrAuthFailed
	}

	payloadBytes, err := decodeBase64URL(parts[1])
	if err != nil {
		return idClaims{}, ErrAuthFailed
	}
	var claims idClaims
	if err := json.Unmarshal(payloadBytes, &claims); err != nil {
		return idClaims{}, ErrAuthFailed
	}
	if strings.TrimRight(claims.Issuer, "/") != strings.TrimRight(m.keycloakIssuer(), "/") {
		return idClaims{}, ErrAuthFailed
	}
	if claims.ExpiresAt == 0 || time.Now().After(time.Unix(int64(claims.ExpiresAt), 0).Add(clockSkew)) {
		return idClaims{}, ErrAuthFailed
	}
	if subtle.ConstantTimeCompare([]byte(claims.Nonce), []byte(nonce)) != 1 {
		return idClaims{}, ErrAuthFailed
	}
	if !audienceContains(claims.Audience, m.cfg.KeycloakClientID) {
		return idClaims{}, ErrAuthFailed
	}
	return claims, nil
}

func (m *Manager) signingKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	m.mu.Lock()
	cached := copyKeys(m.keys)
	fetched := m.keysFetched
	m.mu.Unlock()
	if len(cached) > 0 && time.Since(fetched) < jwksTTL {
		return cached, nil
	}

	fetchedKeys, err := m.fetchSigningKeys(ctx)
	if err != nil {
		if len(cached) > 0 {
			return cached, nil
		}
		return nil, ErrAuthFailed
	}
	m.mu.Lock()
	m.keys = fetchedKeys
	m.keysFetched = time.Now()
	m.mu.Unlock()
	return fetchedKeys, nil
}

func (m *Manager) fetchSigningKeys(ctx context.Context) (map[string]*rsa.PublicKey, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, m.keycloakEndpoint("certs"), nil)
	if err != nil {
		return nil, err
	}
	response, err := m.client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, ErrAuthFailed
	}
	var set struct {
		Keys []struct {
			KeyID     string `json:"kid"`
			KeyType   string `json:"kty"`
			Algorithm string `json:"alg"`
			Modulus   string `json:"n"`
			Exponent  string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 2<<20)).Decode(&set); err != nil {
		return nil, err
	}
	keys := make(map[string]*rsa.PublicKey)
	for _, entry := range set.Keys {
		if !strings.EqualFold(entry.KeyType, "RSA") {
			continue
		}
		if entry.Algorithm != "" && !strings.EqualFold(entry.Algorithm, "RS256") {
			continue
		}
		modulusBytes, err := decodeBase64URL(entry.Modulus)
		if err != nil {
			continue
		}
		exponentBytes, err := decodeBase64URL(entry.Exponent)
		if err != nil {
			continue
		}
		exponent := int(new(big.Int).SetBytes(exponentBytes).Int64())
		if exponent < 3 {
			continue
		}
		keys[entry.KeyID] = &rsa.PublicKey{
			N: new(big.Int).SetBytes(modulusBytes),
			E: exponent,
		}
	}
	if len(keys) == 0 {
		return nil, ErrAuthFailed
	}
	return keys, nil
}

// Allowed reports whether an e-mail matches the configured allow-list.
// Entries may be an exact address, @domain, or a bare domain. An empty list
// accepts every authenticated account.
func Allowed(accounts []string, email string) bool {
	if len(accounts) == 0 {
		return true
	}
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return false
	}
	domain := ""
	if at := strings.LastIndex(email, "@"); at >= 0 {
		domain = email[at+1:]
	}
	for _, entry := range accounts {
		entry = strings.ToLower(strings.TrimSpace(entry))
		switch {
		case strings.HasPrefix(entry, "@"):
			if domain != "" && domain == strings.TrimPrefix(entry, "@") {
				return true
			}
		case strings.Contains(entry, "@"):
			if email == entry {
				return true
			}
		default:
			if domain != "" && domain == entry {
				return true
			}
		}
	}
	return false
}

// IsLocalURL reports whether value is a same-origin absolute path that is safe
// to use as a redirect target. It rejects absolute and protocol-relative URLs,
// backslashes, control characters and their percent-encoded forms, which
// browsers may normalise into a different host.
func IsLocalURL(value string) bool {
	if value == "" || value[0] != '/' {
		return false
	}
	if len(value) > 1 && (value[1] == '/' || value[1] == '\\') {
		return false
	}
	for i := 0; i < len(value); i++ {
		if value[i] < 0x20 || value[i] == 0x7f || value[i] == '\\' {
			return false
		}
	}
	lower := strings.ToLower(value)
	if strings.Contains(lower, "%5c") || strings.Contains(lower, "%0d") || strings.Contains(lower, "%0a") {
		return false
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.IsAbs() || parsed.Host != "" || parsed.Scheme != "" || parsed.User != nil || parsed.Opaque != "" {
		return false
	}
	if parsed.Path == "" || parsed.Path[0] != '/' {
		return false
	}
	if len(parsed.Path) > 1 && (parsed.Path[1] == '/' || parsed.Path[1] == '\\') {
		return false
	}
	if strings.Contains(parsed.Path, "\\") {
		return false
	}
	// Never bounce back into the login page; that would loop after a sign-in.
	if parsed.Path == "/login" {
		return false
	}
	return true
}

// SafeReturnTo keeps a post-login redirect on this origin and rejects protocol
// relative or absolute URLs that could be used as an open redirect.
func SafeReturnTo(value string) string {
	value = strings.TrimSpace(value)
	if !IsLocalURL(value) {
		return "/"
	}
	return value
}

func audienceContains(raw json.RawMessage, clientID string) bool {
	if len(raw) == 0 {
		return false
	}
	var single string
	if err := json.Unmarshal(raw, &single); err == nil {
		return single == clientID
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		for _, candidate := range list {
			if candidate == clientID {
				return true
			}
		}
	}
	return false
}

func decodeBase64URL(value string) ([]byte, error) {
	if decoded, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	return base64.URLEncoding.DecodeString(value)
}

func randomToken(size int) (string, error) {
	buffer := make([]byte, size)
	if _, err := rand.Read(buffer); err != nil {
		return "", err
	}
	return hex.EncodeToString(buffer), nil
}

func copyKeys(source map[string]*rsa.PublicKey) map[string]*rsa.PublicKey {
	if len(source) == 0 {
		return nil
	}
	cloned := make(map[string]*rsa.PublicKey, len(source))
	for key, value := range source {
		cloned[key] = value
	}
	return cloned
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return "authentication failed"
}
