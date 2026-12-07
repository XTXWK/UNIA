// Package auth holds the invite, sign-up, e-mail confirmation, login and session
// rules. It knows nothing about HTTP; httpapi only translates requests and errors.
package auth

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/mail"
	"regexp"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	mailer "github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
)

// Errors returned to callers. Their messages are safe to show to a client.
var (
	ErrConviteInvalido     = errors.New("convite inválido ou expirado")
	ErrUsuarioInvalido     = errors.New("nome de usuário inválido")
	ErrUsuarioIndisponivel = errors.New("nome de usuário indisponível")
	ErrSenhaFraca          = errors.New("a senha deve ter de 12 a 128 caracteres")
	ErrTokenInvalido       = errors.New("token inválido ou expirado")
	ErrCredenciais         = errors.New("usuário ou senha inválidos")
	ErrEmailNaoConfirmado  = errors.New("e-mail ainda não confirmado")
	ErrMuitasTentativas    = errors.New("muitas tentativas; tente mais tarde")
	ErrSessaoInvalida      = errors.New("sessão inválida ou expirada")
	ErrEmailInvalido       = errors.New("e-mail inválido")
	ErrEmailJaCadastrado   = errors.New("e-mail já cadastrado")
)

const (
	minSenha = 12
	maxSenha = 128
	// maxChaveUsuario bounds the attempt-limit keys built from client input.
	maxChaveUsuario = 64
)

var usuarioRe = regexp.MustCompile(`^[a-z0-9._-]{3,32}$`)

// Config tunes the service. Zero durations and limits fall back to the defaults.
type Config struct {
	// WebBaseURL is the front-end origin used in e-mail links, e.g. http://localhost:3000.
	WebBaseURL         string
	InviteTTL          time.Duration
	ConfirmTTL         time.Duration
	SessionTTL         time.Duration
	SessionIdleTTL     time.Duration
	MaxFailuresPerUser int
	MaxFailuresPerIP   int
	FailureWindow      time.Duration
	// ResendWindow, MaxResendsPerUser and MaxResendsPerIP limit the resends of the
	// confirmation e-mail (POST /auth/reenviar-confirmacao).
	// MaxResendsPerUserPerDay also caps an account over 24 h.
	ResendWindow            time.Duration
	MaxResendsPerUser       int
	MaxResendsPerUserPerDay int
	MaxResendsPerIP         int
	// MaxResendsInFlight bounds the resends running in the background at once.
	MaxResendsInFlight int
	// Logger receives failures of background e-mails; nil discards them.
	Logger *slog.Logger
	// Now is the clock; nil means time.Now. Tests inject a fake one.
	Now func() time.Time
}

func (c Config) withDefaults() Config {
	setDur := func(d *time.Duration, def time.Duration) {
		if *d <= 0 {
			*d = def
		}
	}
	setDur(&c.InviteTTL, 7*24*time.Hour)
	setDur(&c.ConfirmTTL, 24*time.Hour)
	setDur(&c.SessionTTL, 7*24*time.Hour)
	setDur(&c.SessionIdleTTL, 12*time.Hour)
	setDur(&c.FailureWindow, 15*time.Minute)
	setDur(&c.ResendWindow, time.Hour)
	if c.MaxFailuresPerUser <= 0 {
		c.MaxFailuresPerUser = 5
	}
	if c.MaxFailuresPerIP <= 0 {
		c.MaxFailuresPerIP = 30
	}
	if c.MaxResendsPerUser <= 0 {
		c.MaxResendsPerUser = 3
	}
	if c.MaxResendsPerUserPerDay <= 0 {
		c.MaxResendsPerUserPerDay = 6
	}
	if c.MaxResendsInFlight <= 0 {
		c.MaxResendsInFlight = 32
	}
	if c.MaxResendsPerIP <= 0 {
		c.MaxResendsPerIP = 20
	}
	if c.Logger == nil {
		c.Logger = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	c.WebBaseURL = strings.TrimRight(c.WebBaseURL, "/")
	return c
}

// Service implements the auth rules on top of Postgres.
type Service struct {
	db     *pgxpool.Pool
	mailer mailer.Mailer
	cfg    Config
	// dummyHash is verified when the username does not exist, so the response
	// takes as long as for a wrong password. Computed once, up front.
	dummyHash string
	// envios tracks the background work of resends (see EsperarEnvios); vagas
	// bounds it; encerrando (under enviosMu) refuses new work on shutdown.
	envios     sync.WaitGroup
	enviosMu   sync.Mutex
	encerrando bool
	vagas      chan struct{}
}

// New returns a Service.
func New(db *pgxpool.Pool, m mailer.Mailer, cfg Config) *Service {
	b := make([]byte, 16)
	_, _ = rand.Read(b)
	dummy, err := HashPassword(hex.EncodeToString(b))
	if err != nil {
		panic(err) // crypto/rand failure: nothing sensible to do
	}
	cfg = cfg.withDefaults()
	return &Service{db: db, mailer: m, cfg: cfg, dummyHash: dummy, vagas: make(chan struct{}, cfg.MaxResendsInFlight)}
}

// FailureWindow is how long a client stays blocked after too many failures.
func (s *Service) FailureWindow() time.Duration { return s.cfg.FailureWindow }

// SessionTTL is the absolute lifetime of a session.
func (s *Service) SessionTTL() time.Duration { return s.cfg.SessionTTL }

func (s *Service) now() time.Time { return s.cfg.Now().UTC() }

// Usuario is the authenticated user.
type Usuario struct {
	ID      int64
	Usuario string
	Email   string
	// Papel is the stored role name ("professor" or "administrador"); the
	// authorization decision is made by package authz, never from this field.
	Papel string
}

// Sessao is a freshly created session. Token goes only into the cookie.
type Sessao struct {
	Token    string
	ExpiraEm time.Time
	Usuario  Usuario
}

// Cadastro is a sign-up request.
type Cadastro struct {
	Convite string
	Usuario string
	Senha   string
}

// CriarConvite stores an invite for email and sends it the sign-up link.
func (s *Service) CriarConvite(ctx context.Context, email string) error {
	email, err := normalizeEmail(email)
	if err != nil {
		return err
	}
	token, hash, err := newToken()
	if err != nil {
		return err
	}
	now := s.now()
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var exists bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM usuarios WHERE email = $1)`, email).Scan(&exists); err != nil {
			return fmt.Errorf("auth: check email: %w", err)
		}
		if exists {
			return ErrEmailJaCadastrado
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO convites (token_hash, email, expira_em, criado_em) VALUES ($1, $2, $3, $4)`,
			hash, email, now.Add(s.cfg.InviteTTL), now); err != nil {
			return fmt.Errorf("auth: insert invite: %w", err)
		}
		// Sent inside the transaction: if sending fails, the invite is not kept.
		return s.send(ctx, mailer.Message{
			To:      email,
			Subject: "Convite para a plataforma de provas",
			Body: "Você foi convidado(a) para a plataforma de provas.\n\n" +
				"Crie seu acesso por este link (vale até " + now.Add(s.cfg.InviteTTL).Format("02/01/2006 15:04 MST") + "):\n" +
				s.cfg.WebBaseURL + "/cadastro#convite=" + token + "\n\n" +
				"Se você não esperava este convite, ignore esta mensagem.\n",
		})
	})
}

// Cadastrar creates the user from a valid invite and sends the confirmation e-mail.
// The invite is consumed atomically, so it works only once even under concurrency;
// invalid data or a taken username leave it unused.
func (s *Service) Cadastrar(ctx context.Context, c Cadastro) error {
	usuario := normalizeUsuario(c.Usuario)
	if !usuarioRe.MatchString(usuario) {
		return ErrUsuarioInvalido
	}
	if n := utf8.RuneCountInString(c.Senha); n < minSenha || n > maxSenha {
		return ErrSenhaFraca
	}
	if c.Convite == "" {
		return ErrConviteInvalido
	}
	now := s.now()
	// Cheap check before the expensive argon2, so made-up invites cannot burn CPU
	// and memory. The atomic consume below is still what guarantees single use.
	var valid bool
	if err := s.db.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM convites WHERE token_hash = $1 AND usado_em IS NULL AND expira_em > $2)`,
		hashToken(c.Convite), now).Scan(&valid); err != nil {
		return fmt.Errorf("auth: check invite: %w", err)
	}
	if !valid {
		return ErrConviteInvalido
	}
	senhaHash, err := HashPassword(c.Senha)
	if err != nil {
		return err
	}
	confToken, confHash, err := newToken()
	if err != nil {
		return err
	}

	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var conviteID int64
		var email string
		err := tx.QueryRow(ctx,
			`UPDATE convites SET usado_em = $2
			 WHERE token_hash = $1 AND usado_em IS NULL AND expira_em > $2
			 RETURNING id, email`, hashToken(c.Convite), now).Scan(&conviteID, &email)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrConviteInvalido
		}
		if err != nil {
			return fmt.Errorf("auth: consume invite: %w", err)
		}

		var userID int64
		err = tx.QueryRow(ctx,
			`INSERT INTO usuarios (usuario, email, senha_hash, criado_em) VALUES ($1, $2, $3, $4) RETURNING id`,
			usuario, email, senhaHash, now).Scan(&userID)
		var pgErr *pgconn.PgError
		if errors.As(err, &pgErr) && pgErr.Code == "23505" {
			if pgErr.ConstraintName == "usuarios_usuario_key" {
				return ErrUsuarioIndisponivel
			}
			// E-mail already registered by another invite.
			return ErrConviteInvalido
		}
		if err != nil {
			return fmt.Errorf("auth: insert user: %w", err)
		}
		if _, err := tx.Exec(ctx, `UPDATE convites SET usuario_id = $2 WHERE id = $1`, conviteID, userID); err != nil {
			return fmt.Errorf("auth: link invite: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO confirmacoes_email (token_hash, usuario_id, expira_em, criado_em) VALUES ($1, $2, $3, $4)`,
			confHash, userID, now.Add(s.cfg.ConfirmTTL), now); err != nil {
			return fmt.Errorf("auth: insert confirmation: %w", err)
		}
		return s.send(ctx, mailer.Message{
			To:      email,
			Subject: "Confirme seu e-mail",
			Body: "Olá, " + usuario + ".\n\n" +
				"Confirme seu e-mail para entrar na plataforma (o link vale por " + hours(s.cfg.ConfirmTTL) + "):\n" +
				s.cfg.WebBaseURL + "/confirmar-email#token=" + confToken + "\n",
		})
	})
}

// ConfirmarEmail marks the user's e-mail as confirmed. Each token works once.
func (s *Service) ConfirmarEmail(ctx context.Context, token string) error {
	if token == "" {
		return ErrTokenInvalido
	}
	now := s.now()
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var userID int64
		err := tx.QueryRow(ctx,
			`UPDATE confirmacoes_email SET usado_em = $2
			 WHERE token_hash = $1 AND usado_em IS NULL AND expira_em > $2
			 RETURNING usuario_id`, hashToken(token), now).Scan(&userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrTokenInvalido
		}
		if err != nil {
			return fmt.Errorf("auth: consume confirmation: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`UPDATE usuarios SET email_confirmado_em = $2 WHERE id = $1 AND email_confirmado_em IS NULL`,
			userID, now); err != nil {
			return fmt.Errorf("auth: confirm user: %w", err)
		}
		return nil
	})
}

// Entrar checks the credentials and opens a session. Unknown user and wrong
// password give the same error; ip is used only for the attempt limit.
func (s *Service) Entrar(ctx context.Context, usuario, senha, ip string) (Sessao, error) {
	usuario = normalizeUsuario(usuario)
	userKey, ipKey := "u:"+truncateRunes(usuario, maxChaveUsuario), "ip:"+truncateRunes(ip, maxChaveUsuario)
	now := s.now()

	reserved, blocked, err := s.reserveAttempt(ctx, now, userKey, ipKey)
	if err != nil {
		return Sessao{}, err
	}
	if blocked {
		return Sessao{}, ErrMuitasTentativas
	}

	var u Usuario
	var senhaHash string
	var confirmado *time.Time
	found := false
	if usuarioRe.MatchString(usuario) {
		err = s.db.QueryRow(ctx,
			`SELECT id, usuario, email, papel, senha_hash, email_confirmado_em FROM usuarios WHERE usuario = $1`,
			usuario).Scan(&u.ID, &u.Usuario, &u.Email, &u.Papel, &senhaHash, &confirmado)
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return Sessao{}, fmt.Errorf("auth: find user: %w", err)
		}
		found = err == nil
	}
	if !found {
		senhaHash = s.dummyHash
	}
	ok, err := VerifyPassword(senhaHash, senha)
	if err != nil {
		return Sessao{}, fmt.Errorf("auth: verify password: %w", err)
	}
	if !found || !ok {
		// The reservation stays as the recorded failure.
		return Sessao{}, ErrCredenciais
	}
	if confirmado == nil {
		if err := s.releaseAttempt(ctx, reserved); err != nil {
			return Sessao{}, err
		}
		return Sessao{}, ErrEmailNaoConfirmado
	}

	token, hash, err := newToken()
	if err != nil {
		return Sessao{}, err
	}
	expira := now.Add(s.cfg.SessionTTL)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		// Success clears the user's failures and releases this attempt's IP entry.
		if _, err := tx.Exec(ctx,
			`DELETE FROM tentativas_login WHERE chave = $1 OR id = ANY($2)`, userKey, reserved); err != nil {
			return fmt.Errorf("auth: clear failures: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO sessoes (token_hash, usuario_id, criada_em, ultimo_uso_em, expira_em) VALUES ($1, $2, $3, $3, $4)`,
			hash, u.ID, now, expira); err != nil {
			return fmt.Errorf("auth: insert session: %w", err)
		}
		return nil
	})
	if err != nil {
		return Sessao{}, err
	}
	return Sessao{Token: token, ExpiraEm: expira, Usuario: u}, nil
}

// Autenticar returns the user of a live session and refreshes its idle timer. It
// reads the database on every call, so a revoked session fails right away.
func (s *Service) Autenticar(ctx context.Context, token string) (Usuario, error) {
	if token == "" {
		return Usuario{}, ErrSessaoInvalida
	}
	now := s.now()
	var u Usuario
	err := s.db.QueryRow(ctx,
		`UPDATE sessoes s SET ultimo_uso_em = $2
		 FROM usuarios u
		 WHERE s.token_hash = $1 AND u.id = s.usuario_id
		   AND s.revogada_em IS NULL AND s.expira_em > $2 AND s.ultimo_uso_em > $3
		 RETURNING u.id, u.usuario, u.email, u.papel`,
		hashToken(token), now, now.Add(-s.cfg.SessionIdleTTL)).Scan(&u.ID, &u.Usuario, &u.Email, &u.Papel)
	if errors.Is(err, pgx.ErrNoRows) {
		return Usuario{}, ErrSessaoInvalida
	}
	if err != nil {
		return Usuario{}, fmt.Errorf("auth: authenticate: %w", err)
	}
	return u, nil
}

// Sair revokes the session. Revoking an unknown or already revoked token is not an error.
func (s *Service) Sair(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if _, err := s.db.Exec(ctx,
		`UPDATE sessoes SET revogada_em = $2 WHERE token_hash = $1 AND revogada_em IS NULL`,
		hashToken(token), s.now()); err != nil {
		return fmt.Errorf("auth: revoke session: %w", err)
	}
	return nil
}

func (s *Service) send(ctx context.Context, m mailer.Message) error {
	if err := s.mailer.Send(ctx, m); err != nil {
		return fmt.Errorf("auth: send e-mail: %w", err)
	}
	return nil
}

func normalizeUsuario(u string) string { return strings.ToLower(strings.TrimSpace(u)) }

func normalizeEmail(e string) (string, error) {
	e = strings.TrimSpace(e)
	addr, err := mail.ParseAddress(e)
	if err != nil || addr.Name != "" || addr.Address != e || len(e) > 254 {
		return "", ErrEmailInvalido
	}
	return strings.ToLower(e), nil
}

func truncateRunes(v string, n int) string {
	if utf8.RuneCountInString(v) <= n {
		return v
	}
	return string([]rune(v)[:n])
}

func hours(d time.Duration) string { return fmt.Sprintf("%d horas", int(d.Hours())) }
