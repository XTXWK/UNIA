package config_test

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/config"
)

func envFrom(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestLoadDefaults(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{
		"DATABASE_URL": "postgres://u:p@localhost:5432/db",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HTTPAddr != ":8080" {
		t.Errorf("HTTPAddr = %q, want :8080", cfg.HTTPAddr)
	}
	if cfg.LogLevel != slog.LevelInfo {
		t.Errorf("LogLevel = %v, want info", cfg.LogLevel)
	}
	if cfg.ShutdownTimeout != 10*time.Second {
		t.Errorf("ShutdownTimeout = %v, want 10s", cfg.ShutdownTimeout)
	}
}

func TestLoadOverrides(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{
		"DATABASE_URL":         "postgresql://u:p@db:5432/db",
		"API_HTTP_ADDR":        ":9000",
		"LOG_LEVEL":            "debug",
		"API_SHUTDOWN_TIMEOUT": "3s",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.HTTPAddr != ":9000" || cfg.LogLevel != slog.LevelDebug || cfg.ShutdownTimeout != 3*time.Second {
		t.Errorf("unexpected config: %+v", cfg)
	}
}

func TestLoadMissingDatabaseURL(t *testing.T) {
	_, err := config.Load(envFrom(map[string]string{}))
	if err == nil || !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("want error naming DATABASE_URL, got %v", err)
	}
}

func TestLoadInvalidDatabaseURLDoesNotLeakValue(t *testing.T) {
	const secret = "mysql://user:s3nha-secreta@host/db"
	_, err := config.Load(envFrom(map[string]string{"DATABASE_URL": secret}))
	if err == nil {
		t.Fatal("want error for non-postgres URL")
	}
	if strings.Contains(err.Error(), "s3nha-secreta") || strings.Contains(err.Error(), secret) {
		t.Fatalf("error leaks the secret value: %v", err)
	}
	if !strings.Contains(err.Error(), "DATABASE_URL") {
		t.Fatalf("error should name the variable: %v", err)
	}
}

func TestLoadInvalidValues(t *testing.T) {
	cases := map[string]map[string]string{
		"LOG_LEVEL":            {"LOG_LEVEL": "barulhento"},
		"API_SHUTDOWN_TIMEOUT": {"API_SHUTDOWN_TIMEOUT": "dez"},
		"WEB_BASE_URL":         {"WEB_BASE_URL": "javascript:alert(1)"},
		"SMTP_ADDR":            {"SMTP_ADDR": "sem-porta"},
		"SMTP_FROM":            {"SMTP_FROM": "não é e-mail"},
		"INVITE_TTL":           {"INVITE_TTL": "-1h"},
		"SESSION_TTL":          {"SESSION_TTL": "sempre"},
		"SESSION_IDLE_TTL":     {"SESSION_IDLE_TTL": "0s"},
		"SMTP_ALLOW_PLAINTEXT": {"SMTP_ALLOW_PLAINTEXT": "talvez"},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			env["DATABASE_URL"] = "postgres://u:p@localhost/db"
			_, err := config.Load(envFrom(env))
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Fatalf("want error naming %s, got %v", name, err)
			}
		})
	}
}

func TestLoadAuthDefaults(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.WebBaseURL != "http://localhost:3000" || cfg.SMTPAddr != "localhost:1025" || cfg.SMTPFrom == "" {
		t.Errorf("mail/web defaults: %+v", cfg)
	}
	if cfg.SMTPAllowPlaintext {
		t.Error("SMTP sem TLS deve ser opt-in")
	}
	if cfg.InviteTTL != 7*24*time.Hour || cfg.SessionTTL != 7*24*time.Hour || cfg.SessionIdleTTL != 12*time.Hour {
		t.Errorf("ttl defaults: invite=%v session=%v idle=%v", cfg.InviteTTL, cfg.SessionTTL, cfg.SessionIdleTTL)
	}
}

func TestLoadSMTPPasswordDoesNotLeak(t *testing.T) {
	_, err := config.Load(envFrom(map[string]string{
		"DATABASE_URL":  "postgres://u:p@localhost/db",
		"SMTP_PASSWORD": "s3nha-smtp",
		"SMTP_ADDR":     "sem-porta",
	}))
	if err == nil || strings.Contains(err.Error(), "s3nha-smtp") {
		t.Fatalf("err = %v", err)
	}
}

func TestLoadArmazenamentoDefaults(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	a := cfg.Armazenamento
	if a.Endpoint != "localhost:9000" || a.PublicEndpoint != "http://localhost:9000" || a.Bucket != "rubrica-materiais" ||
		a.Region != "us-east-1" || a.UseSSL {
		t.Errorf("armazenamento = %+v", a)
	}
	if cfg.MaterialMaxBytes != 20<<20 || cfg.DownloadLinkTTL != 5*time.Minute {
		t.Errorf("MaterialMaxBytes = %d, DownloadLinkTTL = %v", cfg.MaterialMaxBytes, cfg.DownloadLinkTTL)
	}
	// Sem credenciais o servidor não sobe (os subcomandos de convite e papel não precisam delas).
	if err := cfg.ValidarArmazenamento(); err == nil || !strings.Contains(err.Error(), "S3_ACCESS_KEY") {
		t.Errorf("ValidarArmazenamento sem credenciais = %v", err)
	}
}

func TestLoadArmazenamentoOverrides(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{
		"DATABASE_URL":       "postgres://u:p@localhost/db",
		"S3_ENDPOINT":        "minio:9000",
		"S3_PUBLIC_ENDPOINT": "https://arquivos.example.com",
		"S3_ACCESS_KEY":      "chave-ficticia",
		"S3_SECRET_KEY":      "segredo-ficticio",
		"S3_BUCKET":          "outro-bucket",
		"S3_REGION":          "sa-east-1",
		"S3_USE_SSL":         "true",
		"MATERIAL_MAX_BYTES": "1048576",
		"DOWNLOAD_LINK_TTL":  "90s",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	a := cfg.Armazenamento
	if a.Endpoint != "minio:9000" || a.PublicEndpoint != "https://arquivos.example.com" || a.AccessKey != "chave-ficticia" ||
		a.SecretKey != "segredo-ficticio" || a.Bucket != "outro-bucket" || a.Region != "sa-east-1" || !a.UseSSL {
		t.Errorf("armazenamento = %+v", a)
	}
	if cfg.MaterialMaxBytes != 1<<20 || cfg.DownloadLinkTTL != 90*time.Second {
		t.Errorf("MaterialMaxBytes = %d, DownloadLinkTTL = %v", cfg.MaterialMaxBytes, cfg.DownloadLinkTTL)
	}
	if err := cfg.ValidarArmazenamento(); err != nil {
		t.Errorf("ValidarArmazenamento: %v", err)
	}
}

func TestLoadArmazenamentoInvalido(t *testing.T) {
	casos := map[string]string{
		"MATERIAL_MAX_BYTES": "0",
		"DOWNLOAD_LINK_TTL":  "2h", // link longo demais
		"S3_PUBLIC_ENDPOINT": "ftp://x",
		"S3_ENDPOINT":        "http://minio:9000", // host:porta, sem esquema
		"S3_USE_SSL":         "talvez",
	}
	for k, v := range casos {
		_, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", k: v}))
		if err == nil || !strings.Contains(err.Error(), k) {
			t.Errorf("%s=%q: err = %v, want erro citando %s", k, v, err, k)
		}
	}
	// Abaixo de 1 s o S3 recusa assinar: erro já na configuração.
	if _, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "DOWNLOAD_LINK_TTL": "500ms"})); err == nil ||
		!strings.Contains(err.Error(), "DOWNLOAD_LINK_TTL") {
		t.Errorf("DOWNLOAD_LINK_TTL=500ms: err = %v", err)
	}
	// Um MATERIAL_MAX_BYTES absurdo também é recusado.
	if _, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "MATERIAL_MAX_BYTES": "999999999999"})); err == nil {
		t.Error("MATERIAL_MAX_BYTES acima do teto foi aceito")
	}
}

func TestLoadS3SecretDoesNotLeak(t *testing.T) {
	const secret = "s3nha-s3-secreta"
	_, err := config.Load(envFrom(map[string]string{
		"DATABASE_URL": "postgres://u:p@localhost/db", "S3_SECRET_KEY": secret, "DOWNLOAD_LINK_TTL": "x",
	}))
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("err = %v", err)
	}
	cfg, _ := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "S3_SECRET_KEY": secret}))
	if err := cfg.ValidarArmazenamento(); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("ValidarArmazenamento = %v", err)
	}
}

// A6: tetos das provas (quantidades e formatos são parâmetros de cada pedido; a
// configuração só limita).
func TestLoadProvaDefaults(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db"}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ProvaMaxQuestoes != 50 || cfg.ProvaMaxAlternativas != 5 || cfg.ProvaMaxPontos != 100 {
		t.Errorf("prova = %d questões, %d alternativas, %d pontos", cfg.ProvaMaxQuestoes, cfg.ProvaMaxAlternativas, cfg.ProvaMaxPontos)
	}
}

func TestLoadProvaOverrides(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{
		"DATABASE_URL":           "postgres://u:p@localhost/db",
		"PROVA_MAX_QUESTOES":     "80",
		"PROVA_MAX_ALTERNATIVAS": "6",
		"PROVA_MAX_PONTOS":       "10",
	}))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.ProvaMaxQuestoes != 80 || cfg.ProvaMaxAlternativas != 6 || cfg.ProvaMaxPontos != 10 {
		t.Errorf("prova = %d questões, %d alternativas, %d pontos", cfg.ProvaMaxQuestoes, cfg.ProvaMaxAlternativas, cfg.ProvaMaxPontos)
	}
}

func TestLoadProvaInvalida(t *testing.T) {
	cases := map[string][]string{
		"PROVA_MAX_QUESTOES":     {"0", "201", "muitas", "-1"},
		"PROVA_MAX_ALTERNATIVAS": {"1", "11", "x"},
		"PROVA_MAX_PONTOS":       {"0", "1001", "1.5"},
	}
	for name, vals := range cases {
		for _, v := range vals {
			_, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", name: v}))
			if err == nil || !strings.Contains(err.Error(), name) {
				t.Errorf("%s=%q: want error naming the variable, got %v", name, v, err)
			}
		}
	}
}

// Limite de pedidos de rascunho de IA por professor por hora (padrão 10).
func TestLoadProvaRascunhosPorHora(t *testing.T) {
	cfg, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db"}))
	if err != nil || cfg.ProvaRascunhosPorHora != 10 {
		t.Fatalf("padrão = %d, %v; want 10", cfg.ProvaRascunhosPorHora, err)
	}
	cfg, err = config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "PROVA_RASCUNHOS_POR_HORA": "25"}))
	if err != nil || cfg.ProvaRascunhosPorHora != 25 {
		t.Fatalf("override = %d, %v; want 25", cfg.ProvaRascunhosPorHora, err)
	}
	for _, v := range []string{"0", "-1", "1001", "dez", "1.5"} {
		_, err := config.Load(envFrom(map[string]string{"DATABASE_URL": "postgres://u:p@localhost/db", "PROVA_RASCUNHOS_POR_HORA": v}))
		if err == nil || !strings.Contains(err.Error(), "PROVA_RASCUNHOS_POR_HORA") {
			t.Errorf("PROVA_RASCUNHOS_POR_HORA=%q: want error naming the variable, got %v", v, err)
		}
	}
}
