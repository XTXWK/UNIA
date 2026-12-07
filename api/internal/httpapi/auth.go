package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
)

// SessionCookie is the session cookie name. The __Host- prefix makes browsers
// require Secure, Path=/ and no Domain.
const SessionCookie = "__Host-sessao"

const maxAuthBody = 8 << 10

type usuarioKey struct{}

// UsuarioFrom returns the user put in the context by the policy of non-public routes.
func UsuarioFrom(ctx context.Context) (auth.Usuario, bool) {
	u, ok := ctx.Value(usuarioKey{}).(auth.Usuario)
	return u, ok
}

type authHandlers struct {
	logger *slog.Logger
	svc    *auth.Service
}

func (a authHandlers) register(rt *router) {
	rt.handle("POST /auth/cadastro", publica(), http.HandlerFunc(a.cadastro))
	rt.handle("POST /auth/confirmar-email", publica(), http.HandlerFunc(a.confirmarEmail))
	rt.handle("POST /auth/entrar", publica(), http.HandlerFunc(a.entrar))
	rt.handle("POST /auth/sair", publica(), http.HandlerFunc(a.sair))
	rt.handle("POST /auth/reenviar-confirmacao", publica(), http.HandlerFunc(a.reenviarConfirmacao))
	rt.handle("GET /auth/sessao", autenticado(), http.HandlerFunc(a.sessao))
}

type usuarioJSON struct {
	ID      int64  `json:"id"`
	Usuario string `json:"usuario"`
	Email   string `json:"email"`
	Papel   string `json:"papel"`
}

func toJSON(u auth.Usuario) usuarioJSON {
	return usuarioJSON{ID: u.ID, Usuario: u.Usuario, Email: u.Email, Papel: u.Papel}
}

func (a authHandlers) cadastro(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Convite string `json:"convite"`
		Usuario string `json:"usuario"`
		Senha   string `json:"senha"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := a.svc.Cadastrar(r.Context(), auth.Cadastro{Convite: req.Convite, Usuario: req.Usuario, Senha: req.Senha})
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, map[string]string{"status": "confirmacao_enviada"})
}

func (a authHandlers) confirmarEmail(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Token string `json:"token"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	if err := a.svc.ConfirmarEmail(r.Context(), req.Token); err != nil {
		a.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// reenviarConfirmacao answers the same 200 whether the account exists, is confirmed
// or not; only the per-IP limit (the same for any e-mail) changes the answer.
func (a authHandlers) reenviarConfirmacao(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Email string `json:"email"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	err := a.svc.ReenviarConfirmacao(r.Context(), req.Email, clientIP(r))
	if errors.Is(err, auth.ErrMuitasTentativas) {
		w.Header().Set("Retry-After", strconv.Itoa(int(a.svc.ResendWindow().Seconds())))
		writeError(w, http.StatusTooManyRequests, "muitas_tentativas")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "pedido_recebido"})
}

func (a authHandlers) entrar(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Usuario string `json:"usuario"`
		Senha   string `json:"senha"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	s, err := a.svc.Entrar(r.Context(), req.Usuario, req.Senha, clientIP(r))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	// A session that came with the request is replaced, not left alive.
	if old, err := r.Cookie(SessionCookie); err == nil {
		if err := a.svc.Sair(r.Context(), old.Value); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name:     SessionCookie,
		Value:    s.Token,
		Path:     "/",
		MaxAge:   int(time.Until(s.ExpiraEm).Seconds()),
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteLaxMode,
	})
	writeJSON(w, http.StatusOK, map[string]any{"usuario": toJSON(s.Usuario)})
}

func (a authHandlers) sair(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(SessionCookie); err == nil {
		if err := a.svc.Sair(r.Context(), c.Value); err != nil {
			a.fail(w, r, err)
			return
		}
	}
	http.SetCookie(w, &http.Cookie{
		Name: SessionCookie, Value: "", Path: "/", MaxAge: -1,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteLaxMode,
	})
	w.WriteHeader(http.StatusNoContent)
}

func (a authHandlers) sessao(w http.ResponseWriter, r *http.Request) {
	u, _ := UsuarioFrom(r.Context())
	writeJSON(w, http.StatusOK, map[string]any{"usuario": toJSON(u)})
}

// fail maps a service error to a generic client response; details go only to the log.
func (a authHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, auth.ErrConviteInvalido):
		writeError(w, http.StatusBadRequest, "convite_invalido")
	case errors.Is(err, auth.ErrUsuarioInvalido):
		writeError(w, http.StatusBadRequest, "usuario_invalido")
	case errors.Is(err, auth.ErrSenhaFraca):
		writeError(w, http.StatusBadRequest, "senha_fraca")
	case errors.Is(err, auth.ErrUsuarioIndisponivel):
		writeError(w, http.StatusConflict, "usuario_indisponivel")
	case errors.Is(err, auth.ErrTokenInvalido):
		writeError(w, http.StatusBadRequest, "token_invalido")
	case errors.Is(err, auth.ErrCredenciais):
		writeError(w, http.StatusUnauthorized, "credenciais_invalidas")
	case errors.Is(err, auth.ErrEmailNaoConfirmado):
		writeError(w, http.StatusForbidden, "email_nao_confirmado")
	case errors.Is(err, auth.ErrMuitasTentativas):
		w.Header().Set("Retry-After", strconv.Itoa(int(a.svc.FailureWindow().Seconds())))
		writeError(w, http.StatusTooManyRequests, "muitas_tentativas")
	case errors.Is(err, auth.ErrSessaoInvalida):
		writeError(w, http.StatusUnauthorized, "nao_autenticado")
	default:
		a.logger.LogAttrs(r.Context(), slog.LevelError, "auth request failed",
			slog.String("request_id", requestIDFrom(r.Context())),
			slog.String("path", r.URL.Path),
			slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "erro_interno")
	}
}

// decodeJSON requires a JSON body (a cross-site HTML form cannot send one without a
// CORS preflight) and rejects unknown fields and oversized bodies.
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any) bool {
	return decodeJSONMax(w, r, dst, maxAuthBody)
}

// decodeJSONMax is decodeJSON with a body limit of maxBytes.
func decodeJSONMax(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "requisicao_invalida")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		writeError(w, http.StatusBadRequest, "requisicao_invalida")
		return false
	}
	// Exactly one JSON value: anything after it is refused, not ignored.
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		writeError(w, http.StatusBadRequest, "requisicao_invalida")
		return false
	}
	return true
}

// clientIP uses the TCP peer address. X-Forwarded-For is not trusted (premissa em
// docs/spec/perguntas-abertas.md) until a reverse proxy is part of the deploy.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"erro": code})
}
