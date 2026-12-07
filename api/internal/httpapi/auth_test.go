package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/httpapi"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

// Dados fictícios.
const (
	emailProf = "prof.ficticio@example.com"
	userProf  = "prof.ficticio"
	senhaProf = "senha-ficticia-123"
)

type authEnv struct {
	h    http.Handler
	svc  *auth.Service
	mail *mail.Recorder
	logs *bytes.Buffer
	db   *pgxpool.Pool
}

func newAuthEnv(t *testing.T) *authEnv {
	t.Helper()
	db := testdb.Fresh(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if err := migrate.Up(context.Background(), db, logger); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	rec := &mail.Recorder{}
	svc := auth.New(db, rec, auth.Config{
		WebBaseURL:         "http://localhost:3000",
		InviteTTL:          7 * 24 * time.Hour,
		ConfirmTTL:         24 * time.Hour,
		SessionTTL:         7 * 24 * time.Hour,
		SessionIdleTTL:     12 * time.Hour,
		MaxFailuresPerUser: 5,
		MaxFailuresPerIP:   30,
		FailureWindow:      15 * time.Minute,
		Logger:             logger,
	})
	return &authEnv{h: httpapi.NewHandler(logger, db, httpapi.Servicos{Auth: svc, Sujeitos: authz.NewStore(db)}), svc: svc, mail: rec, logs: &logs, db: db}
}

var linkTokenRe = regexp.MustCompile(`#(?:convite|token)=([A-Za-z0-9_-]+)`)

func (e *authEnv) lastToken(t *testing.T) string {
	t.Helper()
	msgs := e.mail.Messages()
	if len(msgs) == 0 {
		t.Fatal("nenhum e-mail enviado")
	}
	m := linkTokenRe.FindStringSubmatch(msgs[len(msgs)-1].Body)
	if m == nil {
		t.Fatalf("e-mail sem token: %q", msgs[len(msgs)-1].Body)
	}
	return m[1]
}

func (e *authEnv) do(t *testing.T, method, path string, body any, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var r *http.Request
	if body != nil {
		b, _ := json.Marshal(body)
		r = httptest.NewRequest(method, path, bytes.NewReader(b))
		r.Header.Set("Content-Type", "application/json")
	} else {
		r = httptest.NewRequest(method, path, nil)
	}
	r.RemoteAddr = "203.0.113.7:51000"
	for _, c := range cookies {
		r.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	return rec
}

func errCode(t *testing.T, rec *httptest.ResponseRecorder) string {
	t.Helper()
	var b struct {
		Erro string `json:"erro"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &b); err != nil {
		t.Fatalf("corpo não é JSON: %q", rec.Body.String())
	}
	return b.Erro
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == "__Host-sessao" {
			return c
		}
	}
	t.Fatalf("resposta sem cookie de sessão; Set-Cookie=%q", rec.Header().Values("Set-Cookie"))
	return nil
}

// signup runs invite → POST /auth/cadastro → POST /auth/confirmar-email.
func (e *authEnv) signup(t *testing.T) {
	t.Helper()
	if err := e.svc.CriarConvite(context.Background(), emailProf); err != nil {
		t.Fatalf("CriarConvite: %v", err)
	}
	rec := e.do(t, http.MethodPost, "/auth/cadastro", map[string]string{
		"convite": e.lastToken(t), "usuario": userProf, "senha": senhaProf,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("cadastro: %d %s", rec.Code, rec.Body)
	}
	rec = e.do(t, http.MethodPost, "/auth/confirmar-email", map[string]string{"token": e.lastToken(t)})
	if rec.Code != http.StatusNoContent {
		t.Fatalf("confirmar: %d %s", rec.Code, rec.Body)
	}
}

func (e *authEnv) login(t *testing.T) *http.Cookie {
	t.Helper()
	rec := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": senhaProf})
	if rec.Code != http.StatusOK {
		t.Fatalf("entrar: %d %s", rec.Code, rec.Body)
	}
	return sessionCookie(t, rec)
}

func TestHTTPCadastroSemConvite(t *testing.T) {
	e := newAuthEnv(t)
	rec := e.do(t, http.MethodPost, "/auth/cadastro", map[string]string{
		"convite": "nao-existe", "usuario": userProf, "senha": senhaProf,
	})
	if rec.Code != http.StatusBadRequest || errCode(t, rec) != "convite_invalido" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPLoginAntesDeConfirmar(t *testing.T) {
	e := newAuthEnv(t)
	if err := e.svc.CriarConvite(context.Background(), emailProf); err != nil {
		t.Fatalf("CriarConvite: %v", err)
	}
	rec := e.do(t, http.MethodPost, "/auth/cadastro", map[string]string{
		"convite": e.lastToken(t), "usuario": userProf, "senha": senhaProf,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("cadastro: %d %s", rec.Code, rec.Body)
	}
	rec = e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": senhaProf})
	if rec.Code != http.StatusForbidden || errCode(t, rec) != "email_nao_confirmado" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Fatal("não deveria emitir cookie")
	}
}

// Critério: sessão em cookie HttpOnly, Secure e SameSite.
func TestHTTPCookieDeSessao(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	rec := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": senhaProf})
	if rec.Code != http.StatusOK {
		t.Fatalf("entrar: %d %s", rec.Code, rec.Body)
	}
	c := sessionCookie(t, rec)
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie = %+v", c)
	}
	if c.MaxAge <= 0 {
		t.Errorf("cookie deveria ter Max-Age, got %d", c.MaxAge)
	}
	if strings.Contains(rec.Body.String(), c.Value) {
		t.Fatal("token não deve aparecer no corpo")
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q", rec.Header().Get("Cache-Control"))
	}
	var body struct {
		Usuario struct {
			Usuario string `json:"usuario"`
			Email   string `json:"email"`
		} `json:"usuario"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	if body.Usuario.Usuario != userProf || body.Usuario.Email != emailProf {
		t.Errorf("body = %s", rec.Body)
	}
}

// Critério: sessão revogada deixa de valer na próxima requisição.
func TestHTTPSairRevogaSessao(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	c := e.login(t)

	if rec := e.do(t, http.MethodGet, "/auth/sessao", nil, c); rec.Code != http.StatusOK {
		t.Fatalf("sessão: %d %s", rec.Code, rec.Body)
	}
	rec := e.do(t, http.MethodPost, "/auth/sair", nil, c)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("sair: %d %s", rec.Code, rec.Body)
	}
	cleared := sessionCookie(t, rec)
	if cleared.MaxAge >= 0 || cleared.Value != "" {
		t.Errorf("sair deveria apagar o cookie: %+v", cleared)
	}
	rec = e.do(t, http.MethodGet, "/auth/sessao", nil, c)
	if rec.Code != http.StatusUnauthorized || errCode(t, rec) != "nao_autenticado" {
		t.Fatalf("depois de sair: %d %s", rec.Code, rec.Body)
	}
}

func TestHTTPRevogacaoNoBanco(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	c := e.login(t)
	if _, err := e.db.Exec(context.Background(), `UPDATE sessoes SET revogada_em = now()`); err != nil {
		t.Fatalf("revogar: %v", err)
	}
	if rec := e.do(t, http.MethodGet, "/auth/sessao", nil, c); rec.Code != http.StatusUnauthorized {
		t.Fatalf("got %d", rec.Code)
	}
}

// A3a: a sessão informa o papel (tela inicial por papel), lido a cada requisição.
func TestHTTPSessaoMostraPapel(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	c := e.login(t)
	papel := func() string {
		t.Helper()
		rec := e.do(t, http.MethodGet, "/auth/sessao", nil, c)
		if rec.Code != http.StatusOK {
			t.Fatalf("sessão: %d %s", rec.Code, rec.Body)
		}
		var body struct {
			Usuario struct {
				Papel string `json:"papel"`
			} `json:"usuario"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		return body.Usuario.Papel
	}
	if got := papel(); got != "professor" {
		t.Errorf("papel de quem chega por convite = %q, want professor", got)
	}
	if err := authz.NewStore(e.db).DefinirPapel(context.Background(), userProf, authz.Administrador); err != nil {
		t.Fatalf("DefinirPapel: %v", err)
	}
	if got := papel(); got != "administrador" {
		t.Errorf("depois de promover = %q, want administrador", got)
	}
}

func TestHTTPSessaoSemCookie(t *testing.T) {
	e := newAuthEnv(t)
	for _, c := range [][]*http.Cookie{nil, {{Name: "__Host-sessao", Value: "forjado"}}} {
		rec := e.do(t, http.MethodGet, "/auth/sessao", nil, c...)
		if rec.Code != http.StatusUnauthorized || errCode(t, rec) != "nao_autenticado" {
			t.Fatalf("got %d %s", rec.Code, rec.Body)
		}
	}
}

// Critério: login não revela se o usuário existe; há limite de tentativas.
func TestHTTPLoginGenericoELimite(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	a := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": "senha-errada-1234"})
	b := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": "nao.existe", "senha": "senha-errada-1234"})
	if a.Code != http.StatusUnauthorized || b.Code != a.Code || a.Body.String() != b.Body.String() {
		t.Fatalf("respostas diferentes: %d %q vs %d %q", a.Code, a.Body, b.Code, b.Body)
	}
	if errCode(t, a) != "credenciais_invalidas" {
		t.Fatalf("código = %q", errCode(t, a))
	}
	for range 4 {
		e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": "senha-errada-1234"})
	}
	rec := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": senhaProf})
	if rec.Code != http.StatusTooManyRequests || errCode(t, rec) != "muitas_tentativas" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") == "" {
		t.Error("429 deveria ter Retry-After")
	}
}

func TestHTTPExigeJSON(t *testing.T) {
	e := newAuthEnv(t)
	for _, path := range []string{"/auth/entrar", "/auth/cadastro", "/auth/confirmar-email"} {
		for _, ct := range []string{"application/x-www-form-urlencoded", "text/plain", ""} {
			r := httptest.NewRequest(http.MethodPost, path, strings.NewReader(`{}`))
			if ct != "" {
				r.Header.Set("Content-Type", ct)
			}
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, r)
			if rec.Code != http.StatusUnsupportedMediaType {
				t.Fatalf("%s com %q: got %d", path, ct, rec.Code)
			}
		}
	}
	r := httptest.NewRequest(http.MethodPost, "/auth/entrar", strings.NewReader(`{"usuario":`))
	r.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusBadRequest || errCode(t, rec) != "requisicao_invalida" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
}

// Regra 9: nenhum token ou senha nos logs.
func TestHTTPLogsSemSegredos(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	c := e.login(t)
	e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": "senha-errada-1234"})
	e.do(t, http.MethodGet, "/auth/sessao", nil, c)
	e.do(t, http.MethodPost, "/auth/sair", nil, c)

	logs := e.logs.String()
	secrets := []string{senhaProf, "senha-errada-1234", c.Value}
	for _, m := range e.mail.Messages() {
		if tok := linkTokenRe.FindStringSubmatch(m.Body); tok != nil {
			secrets = append(secrets, tok[1])
		}
	}
	for _, s := range secrets {
		if strings.Contains(logs, s) {
			t.Errorf("segredo %q apareceu no log", s[:4]+"...")
		}
	}
}

func TestHTTPUsuarioIndisponivelNaoConsomeConvite(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	if err := e.svc.CriarConvite(context.Background(), "outra.ficticia@example.com"); err != nil {
		t.Fatalf("CriarConvite: %v", err)
	}
	conv := e.lastToken(t)
	rec := e.do(t, http.MethodPost, "/auth/cadastro", map[string]string{"convite": conv, "usuario": userProf, "senha": senhaProf})
	if rec.Code != http.StatusConflict || errCode(t, rec) != "usuario_indisponivel" {
		t.Fatalf("got %d %s", rec.Code, rec.Body)
	}
	rec = e.do(t, http.MethodPost, "/auth/cadastro", map[string]string{"convite": conv, "usuario": "outra.ficticia", "senha": senhaProf})
	if rec.Code != http.StatusCreated {
		t.Fatalf("convite deveria valer: %d %s", rec.Code, rec.Body)
	}
}

// Revisão de segurança B3: entrar com um cookie antigo revoga a sessão antiga.
func TestHTTPLoginRevogaSessaoAnteriorDoCookie(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t)
	old := e.login(t)
	rec := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": senhaProf}, old)
	if rec.Code != http.StatusOK {
		t.Fatalf("entrar: %d", rec.Code)
	}
	if got := e.do(t, http.MethodGet, "/auth/sessao", nil, old); got.Code != http.StatusUnauthorized {
		t.Fatalf("sessão antiga: %d", got.Code)
	}
	if got := e.do(t, http.MethodGet, "/auth/sessao", nil, sessionCookie(t, rec)); got.Code != http.StatusOK {
		t.Fatalf("sessão nova: %d", got.Code)
	}
}

// Erro interno: corpo genérico, detalhe só no log, sem segredo.
func TestHTTPErroInternoGenerico(t *testing.T) {
	e := newAuthEnv(t)
	e.db.Close()
	rec := e.do(t, http.MethodPost, "/auth/entrar", map[string]string{"usuario": userProf, "senha": senhaProf})
	if rec.Code != http.StatusInternalServerError || rec.Body.String() != `{"erro":"erro_interno"}`+"\n" {
		t.Fatalf("got %d %q", rec.Code, rec.Body)
	}
	logs := e.logs.String()
	if !strings.Contains(logs, "auth request failed") || strings.Contains(logs, senhaProf) {
		t.Fatalf("log inesperado: %s", logs)
	}
}
