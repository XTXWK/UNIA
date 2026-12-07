// Command api runs the HTTP API of the exam platform.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/armazenamento"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/config"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/httpapi"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/inicio"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/logging"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/seed"
)

func main() {
	// "api healthcheck" is used by the container healthcheck (the image has no curl).
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck())
	}
	// "api convite criar --email x" sends an invite. Until A3b gives the
	// Administrator an HTTP route, invites are created only from the server.
	if len(os.Args) > 2 && os.Args[1] == "convite" && os.Args[2] == "criar" {
		if err := criarConvite(os.Args[3:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
		return
	}
	// "api usuario papel --usuario x --papel administrador" bootstraps the first
	// Administrator; there is no HTTP route that changes a role.
	if len(os.Args) > 2 && os.Args[1] == "usuario" && os.Args[2] == "papel" {
		if err := definirPapel(os.Args[3:], os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
		return
	}
	// "api dev seed" fills a development database with fictitious data. It refuses
	// to run unless APP_ENV=desenvolvimento and DATABASE_URL is local.
	if len(os.Args) > 2 && os.Args[1] == "dev" && os.Args[2] == "seed" {
		if err := seedDev(os.Getenv, os.Stdout, pgxpool.New); err != nil {
			fmt.Fprintln(os.Stderr, "erro:", err)
			os.Exit(1)
		}
		return
	}
	if err := run(); err != nil {
		slog.New(slog.NewJSONHandler(os.Stderr, nil)).Error("api stopped", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func healthcheck() int {
	addr := os.Getenv("API_HTTP_ADDR")
	if addr == "" {
		addr = ":8080"
	}
	if strings.HasPrefix(addr, ":") {
		addr = "127.0.0.1" + addr
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz") //nolint:gosec // endereço vem da configuração local, não do usuário
	if err != nil {
		return 1
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	if err := cfg.ValidarArmazenamento(); err != nil {
		return err
	}
	logger := logging.New(os.Stdout, cfg.LogLevel)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		// pgx errors may include the connection string; keep the message generic.
		return errors.New("invalid DATABASE_URL")
	}
	defer pool.Close()

	if err := migrate.Up(ctx, pool, logger); err != nil {
		return err
	}

	arm, err := newArmazenamento(ctx, cfg)
	if err != nil {
		return err
	}

	authSvc := newAuthService(cfg, pool, logger)
	srv := &http.Server{
		Addr: cfg.HTTPAddr,
		Handler: httpapi.NewHandler(logger, pool, httpapi.Servicos{
			Auth:      authSvc,
			Sujeitos:  authz.NewStore(pool),
			Cadastros: cadastros.NewStore(pool),
			Inicio:    inicio.NewStore(pool),
			Materiais: materiais.New(pool, arm, materiais.Config{
				MaxBytes: cfg.MaterialMaxBytes, ValidadeLink: cfg.DownloadLinkTTL,
			}),
			Provas: provas.New(pool, provas.Config{
				MaxQuestoes: cfg.ProvaMaxQuestoes, MaxAlternativas: cfg.ProvaMaxAlternativas,
				MaxPontos: float64(cfg.ProvaMaxPontos), MaxRascunhosPorHora: cfg.ProvaRascunhosPorHora,
				Logger: logger,
			}),
			WebBaseURL: cfg.WebBaseURL,
		}),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	errCh := make(chan error, 1)
	go func() {
		logger.Info("api listening", slog.String("addr", cfg.HTTPAddr))
		errCh <- srv.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			return err
		}
	case <-ctx.Done():
		logger.Info("shutting down")
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancel()
	err = srv.Shutdown(shutdownCtx)
	// Confirmation e-mails still going out in the background (resend), with their
	// own time budget: a slow Shutdown must not leave them none.
	mailCtx, cancelMail := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelMail()
	if werr := authSvc.Encerrar(mailCtx); werr != nil {
		logger.Error("pending e-mails not sent", slog.String("error", werr.Error()))
	}
	return err
}

// newArmazenamento connects to the S3 storage and makes sure the bucket exists, so
// a wrong endpoint or key stops the API at startup instead of on the first upload.
func newArmazenamento(ctx context.Context, cfg config.Config) (*armazenamento.S3, error) {
	a := cfg.Armazenamento
	s3, err := armazenamento.NewS3(armazenamento.ConfigS3{
		Endpoint: a.Endpoint, PublicEndpoint: a.PublicEndpoint, AccessKey: a.AccessKey, SecretKey: a.SecretKey,
		Bucket: a.Bucket, Region: a.Region, UseSSL: a.UseSSL,
	})
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	if err := s3.GarantirBucket(ctx, a.Region); err != nil {
		return nil, err
	}
	return s3, nil
}

func newAuthService(cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger) *auth.Service {
	m := mail.SMTP{
		Addr: cfg.SMTPAddr, From: cfg.SMTPFrom, Username: cfg.SMTPUser, Password: cfg.SMTPPassword,
		AllowPlaintext: cfg.SMTPAllowPlaintext,
	}
	return auth.New(pool, m, auth.Config{
		WebBaseURL:     cfg.WebBaseURL,
		InviteTTL:      cfg.InviteTTL,
		SessionTTL:     cfg.SessionTTL,
		SessionIdleTTL: cfg.SessionIdleTTL,
		Logger:         logger,
	})
}

func criarConvite(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("convite criar", flag.ContinueOnError)
	email := fs.String("email", "", "e-mail de quem recebe o convite")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *email == "" {
		return errors.New("use: api convite criar --email pessoa@example.com")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	defer pool.Close()
	if err := migrate.Up(ctx, pool, logging.New(io.Discard, slog.LevelError)); err != nil {
		return err
	}
	if err := newAuthService(cfg, pool, nil).CriarConvite(ctx, *email); err != nil {
		return err
	}
	// The token goes only by e-mail; it is never printed or logged.
	_, err = fmt.Fprintln(out, "convite enviado por e-mail")
	return err
}

func definirPapel(args []string, out io.Writer) error {
	fs := flag.NewFlagSet("usuario papel", flag.ContinueOnError)
	usuario := fs.String("usuario", "", "nome de usuário")
	papel := fs.String("papel", "", "professor ou administrador")
	if err := fs.Parse(args); err != nil {
		return err
	}
	p := authz.ParsePapel(*papel)
	if *usuario == "" || p == 0 {
		return errors.New("use: api usuario papel --usuario fulano --papel administrador|professor")
	}
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	defer pool.Close()
	if err := migrate.Up(ctx, pool, logging.New(io.Discard, slog.LevelError)); err != nil {
		return err
	}
	if err := authz.NewStore(pool).DefinirPapel(ctx, *usuario, p); err != nil {
		return err
	}
	_, err = fmt.Fprintf(out, "papel de %s: %s\n", *usuario, p)
	return err
}

// seedDev checks APP_ENV, SEED_SENHA_DEV and that DATABASE_URL is local (or the
// Compose "postgres" service) before opening any connection, then
// runs the idempotent seed. The password is never printed.
func seedDev(getenv func(string) string, out io.Writer,
	conectar func(context.Context, string) (*pgxpool.Pool, error),
) error {
	sc, err := seed.ConfigDoAmbiente(getenv)
	if err != nil {
		return err
	}
	cfg, err := config.Load(getenv)
	if err != nil {
		return err
	}
	if err := seed.ValidarBanco(cfg.DatabaseURL); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := conectar(ctx, cfg.DatabaseURL)
	if err != nil {
		return errors.New("invalid DATABASE_URL")
	}
	defer pool.Close()
	if err := migrate.Up(ctx, pool, logging.New(io.Discard, slog.LevelError)); err != nil {
		return err
	}
	r, err := seed.Executar(ctx, pool, sc)
	if err != nil {
		return err
	}
	senha := "a de SEED_SENHA_DEV"
	if r.Existentes > 0 {
		// Existing accounts are never changed, so they keep whatever password they had.
		senha = "a de SEED_SENHA_DEV nas contas criadas agora; contas que já existiam mantêm a senha que tinham"
	}
	_, err = fmt.Fprintf(out,
		"seed de desenvolvimento: %d registros criados, %d já existiam\n"+
			"contas: dev.admin (administrador), dev.prof1, dev.prof2, dev.prof3 (professores); senha: %s\n",
		r.Criados, r.Existentes, senha)
	return err
}
