package httpapi_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/httpapi"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

const rotaReenvio = "/auth/reenviar-confirmacao"

func (e *authEnv) esperarEnvios(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.svc.EsperarEnvios(ctx); err != nil {
		t.Fatalf("EsperarEnvios: %v", err)
	}
}

func (e *authEnv) reenviar(t *testing.T, email string) *httptest.ResponseRecorder {
	t.Helper()
	rec := e.do(t, http.MethodPost, rotaReenvio, map[string]string{"email": email})
	e.esperarEnvios(t)
	return rec
}

// cadastroSemConfirmar runs invite → POST /auth/cadastro for email.
func (e *authEnv) cadastroSemConfirmar(t *testing.T, email, usuario string) {
	t.Helper()
	if err := e.svc.CriarConvite(context.Background(), email); err != nil {
		t.Fatalf("CriarConvite: %v", err)
	}
	rec := e.do(t, http.MethodPost, "/auth/cadastro", map[string]string{
		"convite": e.lastToken(t), "usuario": usuario, "senha": senhaProf,
	})
	if rec.Code != http.StatusCreated {
		t.Fatalf("cadastro: %d %s", rec.Code, rec.Body)
	}
}

// Critério: resposta sempre a mesma (200 genérico), exista a conta ou não, esteja
// confirmada ou não.
func TestHTTPReenvioRespostaGenerica(t *testing.T) {
	e := newAuthEnv(t)
	e.signup(t) // prof.ficticio: confirmada
	const naoConfirmada = "outra.ficticia@example.com"
	e.cadastroSemConfirmar(t, naoConfirmada, "outra.ficticia")

	var ref *httptest.ResponseRecorder
	for _, email := range []string{naoConfirmada, emailProf, "nao.existe@example.com", "invalido", ""} {
		rec := e.reenviar(t, email)
		if rec.Code != http.StatusOK {
			t.Fatalf("%q: status %d %s, want 200", email, rec.Code, rec.Body)
		}
		if ref == nil {
			ref = rec
			continue
		}
		if rec.Body.String() != ref.Body.String() {
			t.Errorf("%q: corpo %q difere de %q", email, rec.Body, ref.Body)
		}
		if rec.Header().Get("Content-Type") != ref.Header().Get("Content-Type") ||
			rec.Header().Get("Cache-Control") != ref.Header().Get("Cache-Control") {
			t.Errorf("%q: cabeçalhos diferentes", email)
		}
	}
	var body map[string]any
	if err := json.Unmarshal(ref.Body.Bytes(), &body); err != nil || len(body) != 1 || body["status"] == nil {
		t.Fatalf("corpo inesperado: %q", ref.Body)
	}
	if ref.Header().Get("Cache-Control") != "no-store" {
		t.Error("resposta de /auth/ deveria ter Cache-Control: no-store")
	}

	// Só a conta não confirmada recebeu e-mail novo.
	recebidos := map[string]int{}
	for _, m := range e.mail.Messages() {
		if strings.Contains(m.Body, "/confirmar-email#token=") {
			recebidos[m.To]++
		}
	}
	if recebidos[naoConfirmada] != 2 || recebidos[emailProf] != 1 || len(recebidos) != 2 {
		t.Fatalf("e-mails de confirmação por destinatário = %v", recebidos)
	}
}

// O link reenviado confirma pela rota de sempre, e o anterior deixa de valer.
func TestHTTPReenvioLinkNovoConfirma(t *testing.T) {
	e := newAuthEnv(t)
	e.cadastroSemConfirmar(t, emailProf, userProf)
	antigo := e.lastToken(t)
	if rec := e.reenviar(t, emailProf); rec.Code != http.StatusOK {
		t.Fatalf("reenviar: %d %s", rec.Code, rec.Body)
	}
	novo := e.lastToken(t)
	rec := e.do(t, http.MethodPost, "/auth/confirmar-email", map[string]string{"token": antigo})
	if rec.Code != http.StatusBadRequest || errCode(t, rec) != "token_invalido" {
		t.Fatalf("link antigo: %d %s", rec.Code, rec.Body)
	}
	if rec := e.do(t, http.MethodPost, "/auth/confirmar-email", map[string]string{"token": novo}); rec.Code != http.StatusNoContent {
		t.Fatalf("link novo: %d %s", rec.Code, rec.Body)
	}
	e.login(t)
}

// Critério: limite por IP responde 429 igual para qualquer e-mail.
func TestHTTPReenvioLimitePorIP(t *testing.T) {
	e := newAuthEnv(t)
	for range 20 {
		if rec := e.reenviar(t, "nao.existe@example.com"); rec.Code != http.StatusOK {
			t.Fatalf("dentro do limite: %d %s", rec.Code, rec.Body)
		}
	}
	rec := e.reenviar(t, emailProf)
	if rec.Code != http.StatusTooManyRequests || errCode(t, rec) != "muitas_tentativas" {
		t.Fatalf("acima do limite: %d %s", rec.Code, rec.Body)
	}
	if rec.Header().Get("Retry-After") != "3600" {
		t.Errorf("Retry-After = %q, want 3600 (janela do reenvio)", rec.Header().Get("Retry-After"))
	}
}

func TestHTTPReenvioExigeJSON(t *testing.T) {
	e := newAuthEnv(t)
	for _, ct := range []string{"application/x-www-form-urlencoded", "text/plain", ""} {
		r := httptest.NewRequest(http.MethodPost, rotaReenvio, strings.NewReader(`{"email":"a@example.com"}`))
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusUnsupportedMediaType {
			t.Fatalf("com %q: got %d", ct, rec.Code)
		}
	}
	for _, body := range []string{`{"email":`, `{"email":"a@example.com","usuario":"x"}`, `{"email":1}`} {
		r := httptest.NewRequest(http.MethodPost, rotaReenvio, strings.NewReader(body))
		r.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, r)
		if rec.Code != http.StatusBadRequest || errCode(t, rec) != "requisicao_invalida" {
			t.Fatalf("%s: got %d %s", body, rec.Code, rec.Body)
		}
	}
}

// Critério: nenhum token nem link no log.
func TestHTTPReenvioLogsSemTokenNemLink(t *testing.T) {
	e := newAuthEnv(t)
	e.cadastroSemConfirmar(t, emailProf, userProf)
	for range 4 {
		e.reenviar(t, emailProf)
	}
	logs := e.logs.String()
	for _, m := range e.mail.Messages() {
		if tok := linkTokenRe.FindStringSubmatch(m.Body); tok != nil && strings.Contains(logs, tok[1]) {
			t.Errorf("token %q... apareceu no log", tok[1][:4])
		}
	}
	for _, s := range []string{"#token=", "confirmar-email#", emailProf} {
		if strings.Contains(logs, s) {
			t.Errorf("%q apareceu no log", s)
		}
	}
}

type mailerFalho struct{}

func (mailerFalho) Send(context.Context, mail.Message) error {
	return errors.New("smtp fictício indisponível")
}

// Falha no envio (em segundo plano) vai para o log sem token, link nem e-mail, e a
// resposta continua a mesma.
func TestHTTPReenvioFalhaDeEnvioNoLogSemSegredo(t *testing.T) {
	db := testdb.Fresh(t)
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if err := migrate.Up(context.Background(), db, logger); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	// Conta não confirmada criada direto no banco (o cadastro também mandaria e-mail).
	if _, err := db.Exec(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash) VALUES ($1, $2, 'x')`, userProf, emailProf); err != nil {
		t.Fatalf("insert: %v", err)
	}
	svc := auth.New(db, mailerFalho{}, auth.Config{WebBaseURL: "http://localhost:3000", Logger: logger})
	e := &authEnv{h: httpapi.NewHandler(logger, db, httpapi.Servicos{Auth: svc, Sujeitos: authz.NewStore(db)}), svc: svc, logs: &logs, db: db}

	rec := e.reenviar(t, emailProf)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d %s, want 200", rec.Code, rec.Body)
	}
	out := logs.String()
	if !strings.Contains(out, "confirmation e-mail not sent") {
		t.Fatalf("a falha de envio deveria ir para o log: %s", out)
	}
	for _, s := range []string{"#token=", "confirmar-email#", emailProf} {
		if strings.Contains(out, s) {
			t.Errorf("%q apareceu no log", s)
		}
	}
}
