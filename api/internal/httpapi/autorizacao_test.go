package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/armazenamento"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/inicio"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

const senhaFicticia = "senha-ficticia-123"

type authzEnv struct {
	h    http.Handler
	db   *pgxpool.Pool
	logs *bytes.Buffer
	arm  *armazenamento.Memoria
	// IDs das fixtures
	turma1, turma2, mat, hist int64
	profA, profB, admin       int64
}

// newAuthzEnv monta o servidor real e acrescenta rotas de teste com cada tipo de
// política, já que as rotas de domínio só chegam nas próximas tarefas. Fixtures
// (dados fictícios): profA leciona Matemática na turma 1; profB, Matemática na turma 2.
func newAuthzEnv(t *testing.T) *authzEnv {
	t.Helper()
	db := testdb.Fresh(t)
	ctx := context.Background()
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	if err := migrate.Up(ctx, db, logger); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	svc := auth.New(db, &mail.Recorder{}, auth.Config{WebBaseURL: "http://localhost:3000"})
	arm := armazenamento.NewMemoria()
	mats := materiais.New(db, arm, materiais.Config{MaxBytes: maxBytesTeste, ValidadeLink: validadeLinkTeste})
	r := newRouter(logger, db, Servicos{Auth: svc, Sujeitos: authz.NewStore(db), Cadastros: cadastros.NewStore(db),
		Inicio: inicio.NewStore(db), Materiais: mats, WebBaseURL: "http://localhost:3000",
		Provas: provas.New(db, provas.Config{MaxQuestoes: 50, MaxAlternativas: 5, MaxPontos: 100})})

	ok := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	r.handle("GET /teste/turmas/{turma}", exige(authz.Ler, authz.Turma, alvoDoCaminho), ok)
	r.handle("GET /teste/disciplinas/{disciplina}", exige(authz.Ler, authz.Disciplina, alvoDoCaminho), ok)
	r.handle("GET /teste/turmas/{turma}/disciplinas/{disciplina}/provas", exige(authz.Ler, authz.Prova, alvoDoCaminho), ok)
	r.handle("POST /teste/turmas/{turma}/disciplinas/{disciplina}/provas", exige(authz.Escrever, authz.Prova, alvoDoCaminho), ok)
	r.handle("GET /teste/turmas/{turma}/disciplinas/{disciplina}/materiais", exige(authz.Ler, authz.Material, alvoDoCaminho), ok)
	r.handle("POST /teste/turmas/{turma}/disciplinas/{disciplina}/materiais", exige(authz.Escrever, authz.Material, alvoDoCaminho), ok)
	r.handle("POST /teste/turmas/{turma}", exige(authz.Escrever, authz.Turma, alvoDoCaminho), ok)
	r.handle("POST /teste/disciplinas/{disciplina}", exige(authz.Escrever, authz.Disciplina, alvoDoCaminho), ok)
	r.handle("GET /teste/provas-sem-alvo", exige(authz.Ler, authz.Prova, semAlvo), ok)
	r.handle("POST /teste/cadastros", exige(authz.Escrever, authz.Cadastro, semAlvo), ok)

	e := &authzEnv{h: wrapMiddleware(logger, r), db: db, logs: &logs, arm: arm}
	hash, err := auth.HashPassword(senhaFicticia)
	if err != nil {
		t.Fatal(err)
	}
	user := func(nome, papel string) int64 {
		var id int64
		if err := db.QueryRow(ctx,
			`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
			 VALUES ($1, $1 || '@example.com', $2, $3, now()) RETURNING id`, nome, hash, papel).Scan(&id); err != nil {
			t.Fatalf("usuário %s: %v", nome, err)
		}
		return id
	}
	ins := func(tabela, nome string) int64 {
		var id int64
		if err := db.QueryRow(ctx, `INSERT INTO `+tabela+` (nome) VALUES ($1) RETURNING id`, nome).Scan(&id); err != nil {
			t.Fatalf("%s: %v", tabela, err)
		}
		return id
	}
	e.profA, e.profB, e.admin = user("prof.a", "professor"), user("prof.b", "professor"), user("admin.a", "administrador")
	e.turma1, e.turma2 = ins("turmas", "Turma 1A"), ins("turmas", "Turma 2B")
	e.mat, e.hist = ins("disciplinas", "Matemática"), ins("disciplinas", "História")
	for _, v := range [][3]int64{{e.profA, e.turma1, e.mat}, {e.profB, e.turma2, e.mat}} {
		if _, err := db.Exec(ctx, `INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`,
			v[0], v[1], v[2]); err != nil {
			t.Fatalf("vínculo: %v", err)
		}
	}
	return e
}

func (e *authzEnv) do(t *testing.T, method, path string, c *http.Cookie) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader("{}"))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.9:40000"
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var body struct {
		Erro string `json:"erro"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &body)
	return rec.Code, body.Erro
}

func (e *authzEnv) login(t *testing.T, usuario string) *http.Cookie {
	t.Helper()
	req := httptest.NewRequest(http.MethodPost, "/auth/entrar",
		strings.NewReader(`{"usuario":"`+usuario+`","senha":"`+senhaFicticia+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.9:40000"
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	for _, c := range rec.Result().Cookies() {
		if c.Name == SessionCookie {
			return c
		}
	}
	t.Fatalf("login de %s: %d %s", usuario, rec.Code, rec.Body)
	return nil
}

func id(v int64) string { return strconv.FormatInt(v, 10) }

func TestHTTPMatrizDeAutorizacao(t *testing.T) {
	e := newAuthzEnv(t)
	cookies := map[string]*http.Cookie{
		"prof.a": e.login(t, "prof.a"), "prof.b": e.login(t, "prof.b"), "admin.a": e.login(t, "admin.a"),
	}
	provaT1 := "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/provas"
	casos := []struct {
		quem, method, path string
		want               int
	}{
		// professor vinculado
		{"prof.a", "GET", "/teste/turmas/" + id(e.turma1), 200},
		{"prof.a", "GET", "/teste/disciplinas/" + id(e.mat), 200},
		{"prof.a", "GET", provaT1, 200},
		{"prof.a", "POST", provaT1, 200},
		{"prof.a", "GET", "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/materiais", 200},
		// professor sem vínculo: outra turma, outra disciplina, outro professor
		{"prof.a", "GET", "/teste/turmas/" + id(e.turma2), 403},
		{"prof.a", "GET", "/teste/disciplinas/" + id(e.hist), 403},
		{"prof.a", "GET", "/teste/turmas/" + id(e.turma2) + "/disciplinas/" + id(e.mat) + "/provas", 403},
		{"prof.a", "GET", "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.hist) + "/provas", 403},
		{"prof.b", "GET", provaT1, 403},
		{"prof.b", "POST", provaT1, 403},
		{"prof.a", "POST", "/teste/cadastros", 403},
		{"prof.a", "POST", "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/materiais", 200},
		{"prof.b", "POST", "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/materiais", 403},
		// escrita em turma e disciplina: só pelo Cadastro, nunca direto
		{"prof.a", "POST", "/teste/turmas/" + id(e.turma1), 403},
		{"prof.a", "POST", "/teste/disciplinas/" + id(e.mat), 403},
		// recurso com vínculo exigido e sem alvo: nega
		{"prof.a", "GET", "/teste/provas-sem-alvo", 403},
		// recurso inexistente: mesma resposta que sem vínculo
		{"prof.a", "GET", "/teste/turmas/999999", 403},
		// IDs malformados
		{"prof.a", "GET", "/teste/turmas/abc", 400},
		{"prof.a", "GET", "/teste/turmas/0", 400},
		{"prof.a", "GET", "/teste/turmas/-1", 400},
		// Administrador
		{"admin.a", "POST", "/teste/cadastros", 200},
		{"admin.a", "GET", "/teste/turmas/" + id(e.turma1), 200},
		{"admin.a", "GET", "/teste/disciplinas/" + id(e.mat), 200},
		{"admin.a", "GET", provaT1, 403},
		{"admin.a", "POST", provaT1, 403},
		{"admin.a", "GET", "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/materiais", 403},
		{"admin.a", "POST", "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/materiais", 403},
		{"admin.a", "POST", "/teste/turmas/" + id(e.turma1), 403},
		{"admin.a", "POST", "/teste/disciplinas/" + id(e.mat), 403},
		{"admin.a", "GET", "/teste/provas-sem-alvo", 403},
	}
	for _, c := range casos {
		code, erro := e.do(t, c.method, c.path, cookies[c.quem])
		if code != c.want {
			t.Errorf("%s %s %s = %d (%s), want %d", c.quem, c.method, c.path, code, erro, c.want)
		}
		if c.want == 403 && erro != "acesso_negado" {
			t.Errorf("%s %s %s: erro = %q, want acesso_negado", c.quem, c.method, c.path, erro)
		}
	}
}

func TestHTTPSemSessaoNaRotaProtegida(t *testing.T) {
	e := newAuthzEnv(t)
	code, erro := e.do(t, "GET", "/teste/turmas/"+id(e.turma1), nil)
	if code != 401 || erro != "nao_autenticado" {
		t.Errorf("sem cookie: %d %q", code, erro)
	}
	code, _ = e.do(t, "GET", "/teste/turmas/"+id(e.turma1), &http.Cookie{Name: SessionCookie, Value: "forjado"})
	if code != 401 {
		t.Errorf("cookie forjado: %d", code)
	}
}

// Vínculo e papel são lidos a cada requisição: mudar no banco vale na próxima.
func TestHTTPMudancaDeVinculoValeNaProximaRequisicao(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	path := "/teste/turmas/" + id(e.turma1) + "/disciplinas/" + id(e.mat) + "/provas"
	if code, _ := e.do(t, "GET", path, c); code != 200 {
		t.Fatalf("antes: %d", code)
	}
	if _, err := e.db.Exec(context.Background(), `DELETE FROM vinculos WHERE professor_id = $1`, e.profA); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(t, "GET", path, c); code != 403 {
		t.Errorf("depois de remover o vínculo: %d, want 403", code)
	}
	// Promovido a Administrador, perde a prova também pelo papel.
	if err := authz.NewStore(e.db).DefinirPapel(context.Background(), "prof.a", authz.Administrador); err != nil {
		t.Fatal(err)
	}
	if code, _ := e.do(t, "POST", "/teste/cadastros", c); code != 200 {
		t.Errorf("promovido, cadastro: %d, want 200", code)
	}
}

func TestHTTPNegadoNaoVazaDetalhe(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "admin.a")
	e.logs.Reset()
	code, _ := e.do(t, "GET", "/teste/turmas/"+id(e.turma1)+"/disciplinas/"+id(e.mat)+"/provas", c)
	if code != 403 {
		t.Fatalf("code = %d", code)
	}
	if strings.Contains(e.logs.String(), c.Value) {
		t.Error("o token de sessão apareceu no log")
	}
}
