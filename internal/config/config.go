// Package config loads every environment variable FireConverter needs.
//
// The process reads `.env` and `docker/.env` (best effort, without overriding
// the real environment), validates the values and returns one usable Config.
// Nothing else in the code base reads os.Getenv, which keeps configuration
// auditable from a single file.
package config

import (
	"bufio"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Authentication methods understood by AUTH_METHOD.
const (
	AuthNone     = "none"
	AuthAccount  = "account"
	AuthKeycloak = "keycloak"
)

// Config is the validated runtime configuration.
type Config struct {
	AppPort int
	// AppURL is the public origin used by the OIDC redirect and secure cookies.
	AppURL string
	// WorkDir holds one directory per job. It is erased on the TTL sweep.
	WorkDir string
	// LogLevel is "debug", "info", "warn" or "error".
	LogLevel string
	// TrustProxy makes the server read X-Forwarded-For for the per-IP job cap.
	// It must stay false unless a reverse proxy overwrites the header.
	TrustProxy bool

	MaxUploadBytes     int64
	MaxDurationSeconds int
	// JobTTL is the age after which a job that never finished is swept.
	JobTTL time.Duration
	// JobRetention is how long a finished output stays downloadable. Zero
	// removes the output as soon as the encode finishes.
	JobRetention       time.Duration
	MaxConcurrentJobs  int
	MaxJobsPerIP       int
	TargetSizeMaxBytes int64

	// AuthMethod is "none", "account" or "keycloak". Only server conversion is
	// protected; local conversion always works without an account.
	AuthMethod string
	// AuthSessionTTL is how long a browser stays signed in.
	AuthSessionTTL time.Duration

	AccountLogin          string
	AccountPassword       string
	RecaptchaClientID     string
	RecaptchaClientSecret string

	KeycloakBaseURL      string
	KeycloakRealm        string
	KeycloakClientID     string
	KeycloakClientSecret string
	KeycloakRedirectURI  string
	KeycloakAccounts     []string

	FFmpegPath  string
	FFprobePath string
}

// Load reads the environment, applies defaults and validates the result.
func Load() (*Config, error) {
	loadDotEnv(".env", "docker/.env")

	port, err := envInt("APP_PORT", 3000)
	if err != nil {
		return nil, err
	}
	maxUploadMB, err := envInt64("MAX_UPLOAD_MB", 2048)
	if err != nil {
		return nil, err
	}
	maxDuration, err := envInt("MAX_DURATION_SECONDS", 6*60*60)
	if err != nil {
		return nil, err
	}
	ttlMinutes, err := envInt("JOB_TTL_MINUTES", 60)
	if err != nil {
		return nil, err
	}
	retentionHours, err := envInt("JOB_RETENTION_HOURS", -1)
	if err != nil {
		return nil, err
	}
	concurrent, err := envInt("MAX_CONCURRENT_JOBS", 2)
	if err != nil {
		return nil, err
	}
	perIP, err := envInt("MAX_JOBS_PER_IP", 4)
	if err != nil {
		return nil, err
	}
	targetMaxMB, err := envInt64("TARGET_SIZE_MAX_MB", 4096)
	if err != nil {
		return nil, err
	}
	sessionHours, err := envInt("AUTH_SESSION_HOURS", 24)
	if err != nil {
		return nil, err
	}

	appURL := strings.TrimRight(envString("APP_URL", fmt.Sprintf("http://localhost:%d", port)), "/")
	redirectURI := envString("KEYCLOAK_REDIRECT_URI", "")
	// Support the documented ${APP_URL}/api/auth/callback form even when the
	// shell environment did not define APP_URL before the .env file was read.
	if redirectURI == "" || strings.Contains(redirectURI, "${") {
		redirectURI = appURL + "/api/auth/callback"
	}

	retention := time.Duration(retentionHours) * time.Hour
	if retentionHours < 0 {
		retention = time.Duration(ttlMinutes) * time.Minute
	}

	cfg := &Config{
		AppPort:               port,
		AppURL:                appURL,
		WorkDir:               envString("WORK_DIR", filepath.Join(os.TempDir(), "fireconverter")),
		LogLevel:              strings.ToLower(envString("LOG_LEVEL", "info")),
		TrustProxy:            envBool("APP_TRUST_PROXY", false),
		MaxUploadBytes:        maxUploadMB * 1024 * 1024,
		MaxDurationSeconds:    maxDuration,
		JobTTL:                time.Duration(ttlMinutes) * time.Minute,
		JobRetention:          retention,
		MaxConcurrentJobs:     concurrent,
		MaxJobsPerIP:          perIP,
		TargetSizeMaxBytes:    targetMaxMB * 1024 * 1024,
		AuthMethod:            strings.ToLower(envString("AUTH_METHOD", AuthNone)),
		AuthSessionTTL:        time.Duration(sessionHours) * time.Hour,
		AccountLogin:          envString("ACCOUNT_LOGIN", ""),
		AccountPassword:       envString("ACCOUNT_PASSWORD", ""),
		RecaptchaClientID:     envString("RECAPTCHA_CLIENTID", ""),
		RecaptchaClientSecret: envString("RECAPTCHA_CLIENTSECRET", ""),
		KeycloakBaseURL:       strings.TrimRight(envString("KEYCLOAK_BASE_URL", ""), "/"),
		KeycloakRealm:         envString("KEYCLOAK_REALM", ""),
		KeycloakClientID:      envString("KEYCLOAK_CLIENT_ID", ""),
		KeycloakClientSecret:  envString("KEYCLOAK_CLIENT_SECRET", ""),
		KeycloakRedirectURI:   redirectURI,
		KeycloakAccounts:      envList("KEYCLOAK_ACCOUNTS"),
		FFmpegPath:            envString("FFMPEG_PATH", "ffmpeg"),
		FFprobePath:           envString("FFPROBE_PATH", "ffprobe"),
	}

	switch {
	case cfg.AppPort < 1 || cfg.AppPort > 65535:
		return nil, fmt.Errorf("config: APP_PORT must be between 1 and 65535 (got %d)", cfg.AppPort)
	case !validHTTPURL(cfg.AppURL):
		return nil, fmt.Errorf("config: APP_URL must be an absolute http(s) URL (got %q)", cfg.AppURL)
	case cfg.WorkDir == "":
		return nil, fmt.Errorf("config: WORK_DIR must not be empty")
	case cfg.MaxUploadBytes < 1024*1024:
		return nil, fmt.Errorf("config: MAX_UPLOAD_MB must be at least 1")
	case cfg.MaxDurationSeconds < 1:
		return nil, fmt.Errorf("config: MAX_DURATION_SECONDS must be positive")
	case cfg.JobTTL < time.Minute:
		return nil, fmt.Errorf("config: JOB_TTL_MINUTES must be at least 1")
	case retentionHours < -1:
		return nil, fmt.Errorf("config: JOB_RETENTION_HOURS must be zero or positive")
	case cfg.MaxConcurrentJobs < 1 || cfg.MaxConcurrentJobs > 64:
		return nil, fmt.Errorf("config: MAX_CONCURRENT_JOBS must be between 1 and 64")
	case cfg.MaxJobsPerIP < 1:
		return nil, fmt.Errorf("config: MAX_JOBS_PER_IP must be positive")
	case cfg.TargetSizeMaxBytes < 1024*1024:
		return nil, fmt.Errorf("config: TARGET_SIZE_MAX_MB must be at least 1")
	case cfg.AuthSessionTTL < time.Hour || cfg.AuthSessionTTL > 30*24*time.Hour:
		return nil, fmt.Errorf("config: AUTH_SESSION_HOURS must be between 1 and 720")
	}

	switch cfg.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		return nil, fmt.Errorf("config: LOG_LEVEL must be debug, info, warn or error (got %q)", cfg.LogLevel)
	}

	if err := validateAuth(cfg); err != nil {
		return nil, err
	}

	return cfg, nil
}

// validateAuth checks the method-specific requirements and rejects credentials
// that are too short, equal to the login, or publicly known defaults.
func validateAuth(cfg *Config) error {
	switch cfg.AuthMethod {
	case AuthNone:
		return nil
	case AuthAccount:
		if cfg.AccountLogin == "" {
			return fmt.Errorf("config: ACCOUNT_LOGIN is required when AUTH_METHOD=account")
		}
		if len([]rune(cfg.AccountPassword)) < 12 {
			return fmt.Errorf("config: ACCOUNT_PASSWORD must have at least 12 characters")
		}
		if strings.EqualFold(cfg.AccountPassword, cfg.AccountLogin) {
			return fmt.Errorf("config: ACCOUNT_PASSWORD must differ from ACCOUNT_LOGIN")
		}
		if isKnownDefaultPassword(cfg.AccountPassword) {
			return fmt.Errorf("config: ACCOUNT_PASSWORD must not be a publicly known default")
		}
		if (cfg.RecaptchaClientID == "") != (cfg.RecaptchaClientSecret == "") {
			return fmt.Errorf("config: RECAPTCHA_CLIENTID and RECAPTCHA_CLIENTSECRET must be set together")
		}
		return nil
	case AuthKeycloak:
		if !validHTTPURL(cfg.KeycloakBaseURL) {
			return fmt.Errorf("config: KEYCLOAK_BASE_URL must be an absolute http(s) URL")
		}
		if cfg.KeycloakRealm == "" {
			return fmt.Errorf("config: KEYCLOAK_REALM is required when AUTH_METHOD=keycloak")
		}
		if cfg.KeycloakClientID == "" {
			return fmt.Errorf("config: KEYCLOAK_CLIENT_ID is required when AUTH_METHOD=keycloak")
		}
		if cfg.KeycloakClientSecret == "" {
			return fmt.Errorf("config: KEYCLOAK_CLIENT_SECRET is required when AUTH_METHOD=keycloak")
		}
		if !validHTTPURL(cfg.KeycloakRedirectURI) {
			return fmt.Errorf("config: KEYCLOAK_REDIRECT_URI must be an absolute http(s) URL")
		}
		return nil
	default:
		return fmt.Errorf("config: AUTH_METHOD must be none, account or keycloak (got %q)", cfg.AuthMethod)
	}
}

// isKnownDefaultPassword compares lower-cased values so changing the case does
// not turn a banned default into an accepted one.
func isKnownDefaultPassword(password string) bool {
	known := map[string]bool{
		"admin":          true,
		"admin123":       true,
		"admin1234":      true,
		"changeme":       true,
		"change-me":      true,
		"default":        true,
		"default123":     true,
		"letmein":        true,
		"letmein123":     true,
		"password":       true,
		"password123":    true,
		"password1234":   true,
		"qwertyuiop":     true,
		"123456789012":   true,
		"fireconverter":  true,
		"fireconverter1": true,
	}
	return known[strings.ToLower(strings.TrimSpace(password))]
}

func validHTTPURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != ""
}

// envList splits a space-, comma- or semicolon-separated allow-list.
func envList(key string) []string {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return nil
	}
	return strings.FieldsFunc(raw, func(r rune) bool {
		return r == ' ' || r == ',' || r == ';' || r == '\t' || r == '\n'
	})
}

// Address is the listen address of the HTTP server.
func (c *Config) Address() string {
	return fmt.Sprintf(":%d", c.AppPort)
}

// Prepare creates the work directory.
func (c *Config) Prepare() error {
	if err := os.MkdirAll(c.WorkDir, 0o750); err != nil {
		return fmt.Errorf("config: creating WORK_DIR %s: %w", c.WorkDir, err)
	}
	return nil
}

// loadDotEnv applies KEY=VALUE lines from the given files. Existing environment
// variables always win, and a missing file is not an error.
func loadDotEnv(paths ...string) {
	for _, name := range paths {
		file, err := os.Open(name)
		if err != nil {
			continue
		}
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			line := strings.TrimSpace(scanner.Text())
			if line == "" || strings.HasPrefix(line, "#") {
				continue
			}
			key, value, found := strings.Cut(line, "=")
			if !found {
				continue
			}
			key = strings.TrimSpace(key)
			value = strings.TrimSpace(value)
			value = strings.Trim(value, `"'`)
			value = expandEnvRefs(value)
			if key == "" {
				continue
			}
			if _, exists := os.LookupEnv(key); !exists {
				_ = os.Setenv(key, value)
			}
		}
		_ = file.Close()
	}
}

// envRefPattern matches only ${NAME}, so a literal dollar in a password is not
// expanded by accident.
var envRefPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func expandEnvRefs(value string) string {
	if !strings.Contains(value, "${") {
		return value
	}
	return envRefPattern.ReplaceAllStringFunc(value, func(match string) string {
		name := match[2 : len(match)-1]
		if resolved, ok := os.LookupEnv(name); ok {
			return resolved
		}
		return match
	})
}

func envString(key, fallback string) string {
	if value := strings.TrimSpace(os.Getenv(key)); value != "" {
		return value
	}
	return fallback
}

func envInt(key string, fallback int) (int, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.Atoi(raw)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be an integer (got %q)", key, raw)
	}
	return value, nil
}

func envInt64(key string, fallback int64) (int64, error) {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("config: %s must be an integer (got %q)", key, raw)
	}
	return value, nil
}

// envBool accepts the spellings Docker and systemd users expect.
func envBool(key string, fallback bool) bool {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	switch raw {
	case "1", "true", "yes", "on":
		return true
	case "0", "false", "no", "off":
		return false
	default:
		return fallback
	}
}
