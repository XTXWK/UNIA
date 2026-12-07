package auth

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	mailer "github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
)

// resendSendTimeout bounds the background part of one resend (database and e-mail).
const resendSendTimeout = 30 * time.Second

// resendLockClass namespaces the per-e-mail advisory lock of the resend.
const resendLockClass = rateLockClass + 1

// ResendWindow is how long a client stays blocked after too many resend requests.
func (s *Service) ResendWindow() time.Duration { return s.cfg.ResendWindow }

// ReenviarConfirmacao issues a new confirmation link for an unconfirmed account and
// e-mails it. The result is the same whether the e-mail belongs to an account or
// not, and whether it is confirmed or not: nil, or ErrMuitasTentativas when ip
// passed its limit (counted for every request, so it reveals nothing either).
//
// Only the per-IP count runs before the response. Everything that depends on the
// account (lookup, limits, invalidation, new link, e-mail) runs in the background,
// so not even the database work tells the cases apart by response time.
// EsperarEnvios waits for that work.
//
// The new link invalidates the previous ones. Per account at most
// MaxResendsPerUser confirmation e-mails go out per ResendWindow and
// MaxResendsPerUserPerDay per 24 h, counting the sign-up one; above that nothing
// is sent and nothing is invalidated, so whoever asks in someone else's name
// cannot lock the owner out: the last link sent stays valid in the owner's inbox.
func (s *Service) ReenviarConfirmacao(ctx context.Context, email, ip string) error {
	ipKey := "reenvio:ip:" + truncateRunes(ip, maxChaveUsuario)
	blocked, err := s.recordRequest(ctx, s.now(), ipKey, s.cfg.MaxResendsPerIP, s.cfg.ResendWindow)
	if err != nil {
		return err
	}
	if blocked {
		return ErrMuitasTentativas
	}
	email, err = normalizeEmail(email)
	if err != nil {
		return nil // same answer as for an unknown e-mail
	}
	s.resendInBackground(ctx, email)
	return nil
}

// resendInBackground runs the account-dependent part of a resend after the
// request returns. A failure is logged with the step (and user id, SMTP code or
// SQLSTATE when known) only: never the free text of an error (SMTP replies may
// quote the recipient), the address, the token or the link.
//
// At most MaxResendsInFlight run at once; above that, and once Encerrar was
// called, the request is dropped (logged without data) and the answer is the same.
func (s *Service) resendInBackground(ctx context.Context, email string) {
	ctx = context.WithoutCancel(ctx)
	s.enviosMu.Lock()
	if s.encerrando {
		s.enviosMu.Unlock()
		s.cfg.Logger.LogAttrs(ctx, slog.LevelWarn, "confirmation resend dropped", slog.String("motivo", "encerrando"))
		return
	}
	select {
	case s.vagas <- struct{}{}:
	default:
		s.enviosMu.Unlock()
		s.cfg.Logger.LogAttrs(ctx, slog.LevelWarn, "confirmation resend dropped", slog.String("motivo", "lotado"))
		return
	}
	// Add under the same lock that Encerrar takes before Wait: no Add can race Wait.
	s.envios.Add(1)
	s.enviosMu.Unlock()
	go func() {
		defer s.envios.Done()
		defer func() { <-s.vagas }()
		var userID int64
		// net/http recovers panics only in handlers: one here would stop the API,
		// and an anonymous request reaches this code. The panic value may carry
		// the message, so it is not logged.
		defer func() {
			if r := recover(); r != nil {
				s.cfg.Logger.LogAttrs(ctx, slog.LevelError, "confirmation e-mail panic",
					slog.Int64("usuario_id", userID))
			}
		}()
		ctx, cancel := context.WithTimeout(ctx, resendSendTimeout)
		defer cancel()

		msg, id, err := s.prepareResend(ctx, email)
		userID = id
		if err != nil {
			attrs := []slog.Attr{slog.String("etapa", "banco"), slog.Int64("usuario_id", userID)}
			var pgErr *pgconn.PgError
			if errors.As(err, &pgErr) {
				attrs = append(attrs, slog.String("sqlstate", pgErr.Code))
			}
			s.cfg.Logger.LogAttrs(ctx, slog.LevelError, "confirmation resend failed", attrs...)
			return
		}
		if msg == nil {
			return
		}
		if err := s.mailer.Send(ctx, *msg); err != nil {
			attrs := []slog.Attr{slog.Int64("usuario_id", userID), slog.String("etapa", sendStep(err))}
			var tpErr *textproto.Error
			if errors.As(err, &tpErr) {
				attrs = append(attrs, slog.Int("smtp_code", tpErr.Code))
			}
			s.cfg.Logger.LogAttrs(ctx, slog.LevelError, "confirmation e-mail not sent", attrs...)
		}
	}()
}

// prepareResend stores a new confirmation link for email and returns the message
// to send, or nil when nothing is to be sent (unknown or confirmed account, or a
// per-account limit reached).
func (s *Service) prepareResend(ctx context.Context, email string) (*mailer.Message, int64, error) {
	token, hash, err := newToken()
	if err != nil {
		return nil, 0, err
	}
	now := s.now()
	var msg *mailer.Message
	var userID int64
	// Read committed (explicit): each statement takes its snapshot after the
	// advisory lock, so the count and the invalidation see the previous resend.
	err = pgx.BeginTxFunc(ctx, s.db, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		var usuario string
		var confirmado *time.Time
		// Serializes concurrent resends of the same e-mail.
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, resendLockClass, email); err != nil {
			return fmt.Errorf("auth: lock resend: %w", err)
		}
		err := tx.QueryRow(ctx,
			`SELECT id, usuario, email_confirmado_em FROM usuarios WHERE email = $1`,
			email).Scan(&userID, &usuario, &confirmado)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("auth: find user for resend: %w", err)
		}
		if confirmado != nil {
			return nil
		}
		// The per-account limits count the confirmation rows themselves, so those
		// rows must never be deleted while they are inside the daily window.
		var naJanela, noDia int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FILTER (WHERE criado_em > $2), count(*)
			 FROM confirmacoes_email WHERE usuario_id = $1 AND criado_em > $3`,
			userID, now.Add(-s.cfg.ResendWindow), now.Add(-24*time.Hour)).Scan(&naJanela, &noDia); err != nil {
			return fmt.Errorf("auth: count confirmations: %w", err)
		}
		if naJanela >= s.cfg.MaxResendsPerUser || noDia >= s.cfg.MaxResendsPerUserPerDay {
			return nil
		}
		// '-infinity' is before any clock, so the invalidation does not depend on
		// the clock of a concurrent confirmation or of another instance.
		if _, err := tx.Exec(ctx,
			`UPDATE confirmacoes_email SET expira_em = '-infinity'
			 WHERE usuario_id = $1 AND usado_em IS NULL AND expira_em > criado_em`, userID); err != nil {
			return fmt.Errorf("auth: invalidate confirmations: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO confirmacoes_email (token_hash, usuario_id, expira_em, criado_em) VALUES ($1, $2, $3, $4)`,
			hash, userID, now.Add(s.cfg.ConfirmTTL), now); err != nil {
			return fmt.Errorf("auth: insert confirmation: %w", err)
		}
		msg = &mailer.Message{
			To:      email,
			Subject: "Confirme seu e-mail",
			Body: "Olá, " + usuario + ".\n\n" +
				"Você pediu um novo link de confirmação. Os links anteriores deixaram de valer.\n" +
				"Confirme seu e-mail para entrar na plataforma (o link vale por " + hours(s.cfg.ConfirmTTL) + "):\n" +
				s.cfg.WebBaseURL + "/confirmar-email#token=" + token + "\n\n" +
				"Se você não pediu este e-mail, ignore esta mensagem.\n",
		}
		return nil
	})
	if err != nil {
		return nil, userID, err
	}
	return msg, userID, nil
}

var sendStepRe = regexp.MustCompile(`^mail: ([a-z ]{1,20}):`)

// sendStep returns the fixed step name of a mail package error ("dial", "rcpt",
// ...), or "outro"; never text that came from the server.
func sendStep(err error) string {
	if m := sendStepRe.FindStringSubmatch(err.Error()); m != nil {
		return m[1]
	}
	return "outro"
}

// Encerrar stops taking background work and waits for the pending one, or until
// ctx ends. Call it on shutdown, after srv.Shutdown.
func (s *Service) Encerrar(ctx context.Context) error {
	s.enviosMu.Lock()
	s.encerrando = true
	s.enviosMu.Unlock()
	return s.EsperarEnvios(ctx)
}

// EsperarEnvios waits for the background work, or until ctx ends, and keeps
// taking new work. Tests use it; on shutdown use Encerrar.
func (s *Service) EsperarEnvios(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.envios.Wait()
		close(done)
	}()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("auth: pending e-mails: %w", ctx.Err())
	}
}
