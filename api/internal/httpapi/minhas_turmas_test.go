package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

const rotaMinhasTurmas = "GET /eu/turmas"

// professorSemVinculo cria um professor fictício com e-mail confirmado e nenhum vínculo.
func (e *authzEnv) professorSemVinculo(t *testing.T, nome string) {
	t.Helper()
	hash, err := auth.HashPassword(senhaFicticia)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
		 VALUES ($1, $1 || '@example.com', $2, 'professor', now())`, nome, hash); err != nil {
		t.Fatalf("usuário %s: %v", nome, err)
	}
}

func (e *authzEnv) minhasTurmas(t *testing.T, c *http.Cookie) []map[string]any {
	t.Helper()
	code, got := e.doJSON(t, "GET", "/eu/turmas", "", c)
	if code != 200 {
		t.Fatalf("GET /eu/turmas: %d %v", code, got)
	}
	lista, ok := got["turmas"].([]any)
	if !ok {
		t.Fatalf("resposta sem a lista turmas (precisa ser [] e não null): %v", got)
	}
	out := make([]map[string]any, 0, len(lista))
	for _, v := range lista {
		out = append(out, v.(map[string]any))
	}
	return out
}

func nomes(t *testing.T, v any) []string {
	t.Helper()
	lista, ok := v.([]any)
	if !ok {
		t.Fatalf("esperava lista (nunca null), veio %v", v)
	}
	var out []string
	for _, x := range lista {
		out = append(out, x.(map[string]any)["nome"].(string))
	}
	return out
}

// A rota tem recurso próprio na política, não reaproveita Turma nem Cadastro.
func TestMinhasTurmasTemRecursoProprio(t *testing.T) {
	for _, r := range rotasDoServidor().rotas() {
		if r.pattern != rotaMinhasTurmas {
			continue
		}
		p := r.politica
		if p.publica || !p.exigeRecurso || p.recurso != authz.MinhasTurmas || p.acao != authz.Ler {
			t.Errorf("%s: política = %+v, want exige(Ler, MinhasTurmas)", r.pattern, p)
		}
		return
	}
	t.Fatalf("rota %s não registrada", rotaMinhasTurmas)
}

// Critério: o professor recebe as turmas dos seus vínculos, com as disciplinas que
// leciona em cada uma e os alunos da turma; nada das turmas dos outros.
func TestProfessorListaAsPropriasTurmas(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	for _, a := range []struct{ turma, ident string }{{id(e.turma1), "02"}, {id(e.turma1), "01"}, {id(e.turma2), "01"}} {
		if code, got := e.doJSON(t, "POST", "/turmas/"+a.turma+"/alunos",
			`{"nome":"Aluno Fictício `+a.turma+`-`+a.ident+`","identificador":"`+a.ident+`"}`, admin); code != 201 {
			t.Fatalf("aluno: %d %v", code, got)
		}
	}
	// prof.a leciona também História na turma 1: a turma aparece uma vez, com as duas disciplinas.
	if code, got := e.doJSON(t, "POST", "/vinculos", `{"professor_id":`+id(e.profA)+`,"turma_id":`+id(e.turma1)+
		`,"disciplina_id":`+id(e.hist)+`}`, admin); code != 201 {
		t.Fatalf("vínculo: %d %v", code, got)
	}

	turmas := e.minhasTurmas(t, e.login(t, "prof.a"))
	if len(turmas) != 1 {
		t.Fatalf("prof.a: %d turmas, want 1: %v", len(turmas), turmas)
	}
	tm := turmas[0]
	if int64(tm["id"].(float64)) != e.turma1 || tm["nome"] != "Turma 1A" {
		t.Errorf("turma = %v, want turma 1", tm)
	}
	if got := nomes(t, tm["disciplinas"]); !slices.Equal(got, []string{"História", "Matemática"}) {
		t.Errorf("disciplinas = %v, want [História Matemática]", got)
	}
	want := []string{"Aluno Fictício " + id(e.turma1) + "-01", "Aluno Fictício " + id(e.turma1) + "-02"}
	if got := nomes(t, tm["alunos"]); !slices.Equal(got, want) {
		t.Errorf("alunos = %v, want %v (só da turma 1, por identificador)", got, want)
	}

	// prof.b só vê a turma 2, com o próprio aluno.
	turmasB := e.minhasTurmas(t, e.login(t, "prof.b"))
	if len(turmasB) != 1 || int64(turmasB[0]["id"].(float64)) != e.turma2 {
		t.Fatalf("prof.b: %v, want só a turma 2", turmasB)
	}
	if got := nomes(t, turmasB[0]["alunos"]); !slices.Equal(got, []string{"Aluno Fictício " + id(e.turma2) + "-01"}) {
		t.Errorf("prof.b alunos = %v", got)
	}
}

// Critério: professor sem vínculo recebe lista vazia (200), não erro.
func TestProfessorSemVinculoRecebeListaVazia(t *testing.T) {
	e := newAuthzEnv(t)
	e.professorSemVinculo(t, "prof.c")
	if turmas := e.minhasTurmas(t, e.login(t, "prof.c")); len(turmas) != 0 {
		t.Errorf("prof.c sem vínculo: %v, want []", turmas)
	}
}

// Turma sem alunos vem com alunos: [] (e não null).
func TestMinhasTurmasListasNuncaNulas(t *testing.T) {
	e := newAuthzEnv(t)
	turmas := e.minhasTurmas(t, e.login(t, "prof.a"))
	if len(turmas) != 1 {
		t.Fatalf("prof.a: %v", turmas)
	}
	if a, ok := turmas[0]["alunos"].([]any); !ok || len(a) != 0 {
		t.Errorf("alunos = %v, want []", turmas[0]["alunos"])
	}
}

// Critério: o Administrador recebe 403 acesso_negado.
func TestAdministradorNaoTemMinhasTurmas(t *testing.T) {
	e := newAuthzEnv(t)
	if code, erro := e.do(t, "GET", "/eu/turmas", e.login(t, "admin.a")); code != 403 || erro != "acesso_negado" {
		t.Errorf("admin GET /eu/turmas = %d %q, want 403 acesso_negado", code, erro)
	}
}

// Remover o vínculo tira a turma da lista na próxima requisição.
func TestMinhasTurmasSegueOVinculoAtual(t *testing.T) {
	e := newAuthzEnv(t)
	prof := e.login(t, "prof.a")
	if len(e.minhasTurmas(t, prof)) != 1 {
		t.Fatal("antes: prof.a deveria ter 1 turma")
	}
	if _, err := e.db.Exec(context.Background(), `DELETE FROM vinculos WHERE professor_id = $1`, e.profA); err != nil {
		t.Fatal(err)
	}
	if turmas := e.minhasTurmas(t, prof); len(turmas) != 0 {
		t.Errorf("depois de remover o vínculo: %v, want []", turmas)
	}
}

// Critério: a resposta nunca traz prova, nota ou leitura; só as chaves conhecidas.
func TestMinhasTurmasSemConteudoDeProva(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	if code, _ := e.doJSON(t, "POST", "/turmas/"+id(e.turma1)+"/alunos", `{"nome":"Aluno Fictício","identificador":"01"}`, admin); code != 201 {
		t.Fatal("aluno")
	}
	code, got := e.doJSON(t, "GET", "/eu/turmas", "", e.login(t, "prof.a"))
	if code != 200 {
		t.Fatalf("%d %v", code, got)
	}
	permitidas := []string{"turmas", "id", "nome", "disciplinas", "alunos", "turma_id", "identificador"}
	var chaves []string
	coletarChaves(got, &chaves)
	if len(chaves) == 0 {
		t.Fatal("resposta vazia")
	}
	for _, k := range chaves {
		if !slices.Contains(permitidas, k) {
			t.Errorf("chave inesperada %q", k)
		}
		for _, p := range chavesProibidas {
			if strings.Contains(strings.ToLower(k), p) {
				t.Errorf("chave %q parece conteúdo de prova", k)
			}
		}
	}
}

// Contrato: /eu/turmas no openapi.yaml, com o esquema MinhaTurma fechado.
func TestContratoMinhasTurmas(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	spec := string(raw)
	if !strings.Contains(spec, "\n  /eu/turmas:\n") {
		t.Error("openapi.yaml sem /eu/turmas")
	}
	bloco := esquemaDoContrato(spec, "MinhaTurma")
	if bloco == "" {
		t.Fatal("openapi.yaml sem o esquema MinhaTurma")
	}
	if !strings.Contains(bloco, "additionalProperties: false") {
		t.Error("esquema MinhaTurma deveria ter additionalProperties: false")
	}
	for _, ref := range []string{"#/components/schemas/Disciplina", "#/components/schemas/Aluno"} {
		if !strings.Contains(bloco, ref) {
			t.Errorf("MinhaTurma deveria usar %s (esquemas fechados)", ref)
		}
	}
}

// Dados de aluno nunca ficam em cache, nem na negação.
func TestMinhasTurmasSemCache(t *testing.T) {
	e := newAuthzEnv(t)
	for _, quem := range []string{"prof.a", "admin.a"} {
		req := httptest.NewRequest("GET", "/eu/turmas", nil)
		req.RemoteAddr = "203.0.113.9:40000"
		req.AddCookie(e.login(t, quem))
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s: Cache-Control = %q (status %d), want no-store", quem, got, rec.Code)
		}
	}
}

// Turma dividida: prof.b passa a lecionar História na turma 1 de prof.a. Cada um vê
// só as próprias disciplinas; remover o vínculo pela rota do Administrador tira a
// disciplina (e, sendo a última, a turma) na próxima requisição da mesma sessão.
func TestMinhasTurmasTurmaDivididaERemocaoPelaRota(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	code, v := e.doJSON(t, "POST", "/vinculos", `{"professor_id":`+id(e.profB)+`,"turma_id":`+id(e.turma1)+
		`,"disciplina_id":`+id(e.hist)+`}`, admin)
	if code != 201 {
		t.Fatalf("vínculo: %d %v", code, v)
	}
	profA, profB := e.login(t, "prof.a"), e.login(t, "prof.b")
	disciplinasDa := func(turmas []map[string]any, turma int64) []string {
		for _, tm := range turmas {
			if int64(tm["id"].(float64)) == turma {
				return nomes(t, tm["disciplinas"])
			}
		}
		return nil
	}
	if got := disciplinasDa(e.minhasTurmas(t, profA), e.turma1); !slices.Equal(got, []string{"Matemática"}) {
		t.Errorf("prof.a na turma 1: %v, want [Matemática]", got)
	}
	turmasB := e.minhasTurmas(t, profB)
	if len(turmasB) != 2 || !slices.Equal(disciplinasDa(turmasB, e.turma1), []string{"História"}) {
		t.Errorf("prof.b: %v, want turmas 1 (História) e 2", turmasB)
	}
	if code, _ := e.doJSON(t, "DELETE", "/vinculos/"+idDe(t, v), "", admin); code != 204 {
		t.Fatalf("remover vínculo: %d", code)
	}
	turmasB = e.minhasTurmas(t, profB)
	if len(turmasB) != 1 || int64(turmasB[0]["id"].(float64)) != e.turma2 {
		t.Errorf("prof.b depois da remoção: %v, want só a turma 2", turmasB)
	}
}
