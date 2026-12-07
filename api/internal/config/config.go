// Package config loads the API configuration from environment variables.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Config holds the API settings. Secrets (like DATABASE_URL) must never be logged.
type Config struct {
	HTTPAddr        string
	DatabaseURL     string
	LogLevel        slog.Level
	ShutdownTimeout time.Duration

	// WebBaseURL is the front-end origin used in e-mail links.
	WebBaseURL   string
	SMTPAddr     string
	SMTPFrom     string
	SMTPUser     string
	SMTPPassword string
	// SMTPAllowPlaintext permits sending without STARTTLS (Mailpit in development only).
	SMTPAllowPlaintext bool
	InviteTTL          time.Duration
	SessionTTL         time.Duration
	SessionIdleTTL     time.Duration

	// Armazenamento is the S3-compatible object storage of the materials.
	Armazenamento Armazenamento
	// MaterialMaxBytes is the largest material file accepted.
	MaterialMaxBytes int64
	// DownloadLinkTTL is how long a signed download link works.
	DownloadLinkTTL time.Duration

	// ProvaMaxQuestoes, ProvaMaxAlternativas and ProvaMaxPontos (per question) are
	// the ceilings of an exam; types and amounts come with each request.
	ProvaMaxQuestoes     int
	ProvaMaxAlternativas int
	ProvaMaxPontos       int
	// ProvaRascunhosPorHora is how many AI drafts one professor may ask for per hour.
	ProvaRascunhosPorHora int
}

// Armazenamento holds the S3 settings. SecretKey must never be logged.
type Armazenamento struct {
	// Endpoint (host:port) is where the API sends and deletes objects.
	Endpoint string
	// PublicEndpoint (http(s) URL) is the host the signed links point to, the one
	// the browser reaches (http://localhost:9000 in development).
	PublicEndpoint string
	AccessKey      string
	SecretKey      string
	Bucket         string
	Region         string
	UseSSL         bool
}

const (
	maxMaterialMaxBytes = 500 << 20
	maxDownloadLinkTTL  = time.Hour
	// Ceilings of the exam ceilings (numeric(6,2) holds up to 9999.99 points).
	tetoProvaQuestoes     = 200
	tetoProvaAlternativas = 10
	tetoProvaPontos       = 1000
	tetoRascunhosPorHora  = 1000
)

// Load reads the configuration through getenv (usually os.Getenv).
// Errors name the variable but never echo its value.
func Load(getenv func(string) string) (Config, error) {
	cfg := Config{
		HTTPAddr:        valueOr(getenv("API_HTTP_ADDR"), ":8080"),
		DatabaseURL:     getenv("DATABASE_URL"),
		LogLevel:        slog.LevelInfo,
		ShutdownTimeout: 10 * time.Second,
		WebBaseURL:      strings.TrimRight(valueOr(getenv("WEB_BASE_URL"), "http://localhost:3000"), "/"),
		SMTPAddr:        valueOr(getenv("SMTP_ADDR"), "localhost:1025"),
		SMTPFrom:        valueOr(getenv("SMTP_FROM"), "nao-responda@rubrica.local"),
		SMTPUser:        getenv("SMTP_USER"),
		SMTPPassword:    getenv("SMTP_PASSWORD"),
		InviteTTL:       7 * 24 * time.Hour,
		SessionTTL:      7 * 24 * time.Hour,
		SessionIdleTTL:  12 * time.Hour,
		Armazenamento: Armazenamento{
			Endpoint:       valueOr(getenv("S3_ENDPOINT"), "localhost:9000"),
			PublicEndpoint: strings.TrimRight(valueOr(getenv("S3_PUBLIC_ENDPOINT"), "http://localhost:9000"), "/"),
			AccessKey:      getenv("S3_ACCESS_KEY"),
			SecretKey:      getenv("S3_SECRET_KEY"),
			Bucket:         valueOr(getenv("S3_BUCKET"), "rubrica-materiais"),
			Region:         valueOr(getenv("S3_REGION"), "us-east-1"),
		},
		MaterialMaxBytes:      20 << 20,
		DownloadLinkTTL:       5 * time.Minute,
		ProvaMaxQuestoes:      50,
		ProvaMaxAlternativas:  5,
		ProvaMaxPontos:        100,
		ProvaRascunhosPorHora: 10,
	}

	var errs []error
	switch {
	case cfg.DatabaseURL == "":
		errs = append(errs, errors.New("DATABASE_URL is required"))
	case !strings.HasPrefix(cfg.DatabaseURL, "postgres://") && !strings.HasPrefix(cfg.DatabaseURL, "postgresql://"):
		errs = append(errs, errors.New("DATABASE_URL must be a postgres:// or postgresql:// URL"))
	}

	if v := getenv("LOG_LEVEL"); v != "" {
		if err := cfg.LogLevel.UnmarshalText([]byte(v)); err != nil {
			errs = append(errs, errors.New("LOG_LEVEL must be debug, info, warn or error"))
		}
	}

	if v := getenv("API_SHUTDOWN_TIMEOUT"); v != "" {
		d, err := time.ParseDuration(v)
		if err != nil || d <= 0 {
			errs = append(errs, errors.New("API_SHUTDOWN_TIMEOUT must be a positive duration such as 10s"))
		} else {
			cfg.ShutdownTimeout = d
		}
	}

	if u, err := url.Parse(cfg.WebBaseURL); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		errs = append(errs, errors.New("WEB_BASE_URL must be an http(s) URL such as http://localhost:3000"))
	}
	if _, _, err := net.SplitHostPort(cfg.SMTPAddr); err != nil {
		errs = append(errs, errors.New("SMTP_ADDR must be host:port"))
	}
	if a, err := mail.ParseAddress(cfg.SMTPFrom); err != nil || a.Address != cfg.SMTPFrom {
		errs = append(errs, errors.New("SMTP_FROM must be a plain e-mail address"))
	}
	if v := getenv("SMTP_ALLOW_PLAINTEXT"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, errors.New("SMTP_ALLOW_PLAINTEXT must be true or false"))
		}
		cfg.SMTPAllowPlaintext = b
	}
	errs = appendDuration(errs, getenv, "INVITE_TTL", &cfg.InviteTTL)
	errs = appendDuration(errs, getenv, "SESSION_TTL", &cfg.SessionTTL)
	errs = appendDuration(errs, getenv, "SESSION_IDLE_TTL", &cfg.SessionIdleTTL)

	errs = appendArmazenamento(errs, getenv, &cfg)
	errs = appendInt(errs, getenv, "PROVA_MAX_QUESTOES", 1, tetoProvaQuestoes, &cfg.ProvaMaxQuestoes)
	errs = appendInt(errs, getenv, "PROVA_MAX_ALTERNATIVAS", 2, tetoProvaAlternativas, &cfg.ProvaMaxAlternativas)
	errs = appendInt(errs, getenv, "PROVA_MAX_PONTOS", 1, tetoProvaPontos, &cfg.ProvaMaxPontos)
	errs = appendInt(errs, getenv, "PROVA_RASCUNHOS_POR_HORA", 1, tetoRascunhosPorHora, &cfg.ProvaRascunhosPorHora)

	if len(errs) > 0 {
		return Config{}, fmt.Errorf("invalid configuration: %w", errors.Join(errs...))
	}
	return cfg, nil
}

func appendArmazenamento(errs []error, getenv func(string) string, cfg *Config) []error {
	a := &cfg.Armazenamento
	if h, p, err := net.SplitHostPort(a.Endpoint); err != nil || h == "" || p == "" || strings.Contains(a.Endpoint, "/") {
		errs = append(errs, errors.New("S3_ENDPOINT must be host:port such as minio:9000"))
	}
	if u, err := url.Parse(a.PublicEndpoint); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" ||
		(u.Path != "" && u.Path != "/") {
		errs = append(errs, errors.New("S3_PUBLIC_ENDPOINT must be an http(s) URL such as http://localhost:9000"))
	}
	if v := getenv("S3_USE_SSL"); v != "" {
		b, err := strconv.ParseBool(v)
		if err != nil {
			errs = append(errs, errors.New("S3_USE_SSL must be true or false"))
		}
		a.UseSSL = b
	}
	if v := getenv("MATERIAL_MAX_BYTES"); v != "" {
		n, err := strconv.ParseInt(v, 10, 64)
		if err != nil || n <= 0 || n > maxMaterialMaxBytes {
			errs = append(errs, fmt.Errorf("MATERIAL_MAX_BYTES must be a byte count between 1 and %d", maxMaterialMaxBytes))
		} else {
			cfg.MaterialMaxBytes = n
		}
	}
	errs = appendDuration(errs, getenv, "DOWNLOAD_LINK_TTL", &cfg.DownloadLinkTTL)
	if cfg.DownloadLinkTTL < time.Second || cfg.DownloadLinkTTL > maxDownloadLinkTTL {
		errs = append(errs, errors.New("DOWNLOAD_LINK_TTL must be between 1s and 1h"))
	}
	return errs
}

// ValidarArmazenamento requires the S3 credentials. Only the server needs them;
// the invite and role subcommands load the same configuration without them.
func (c Config) ValidarArmazenamento() error {
	if c.Armazenamento.AccessKey == "" || c.Armazenamento.SecretKey == "" {
		return errors.New("invalid configuration: S3_ACCESS_KEY and S3_SECRET_KEY are required")
	}
	return nil
}

func valueOr(v, def string) string {
	if v == "" {
		return def
	}
	return v
}

// appendDuration parses an optional positive duration variable into dst.
func appendDuration(errs []error, getenv func(string) string, name string, dst *time.Duration) []error {
	v := getenv(name)
	if v == "" {
		return errs
	}
	d, err := time.ParseDuration(v)
	if err != nil || d <= 0 {
		return append(errs, fmt.Errorf("%s must be a positive duration such as 12h", name))
	}
	*dst = d
	return errs
}

// appendInt parses an optional integer variable in [lo, hi] into dst.
func appendInt(errs []error, getenv func(string) string, name string, lo, hi int, dst *int) []error {
	v := getenv(name)
	if v == "" {
		return errs
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return append(errs, fmt.Errorf("%s must be an integer between %d and %d", name, lo, hi))
	}
	*dst = n
	return errs
}
