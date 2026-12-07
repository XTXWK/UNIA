package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

// doJSON faz a requisição com corpo JSON e devolve o status e o corpo decodificado.
func (e *authzEnv) doJSON(t *testing.T, method, path, body string, c *http.Cookie) (int, map[string]any) {
	t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.RemoteAddr = "203.0.113.9:40000"
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var out map[string]any
	if rec.Body.Len() > 0 {
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: corpo não é JSON: %q", method, path, rec.Body)
		}
	}
	return rec.Code, out
}

func idDe(t *testing.T, m map[string]any) string {
	t.Helper()
	v, ok := m["id"].(float64)
	if !ok {
		t.Fatalf("resposta sem id: %v", m)
	}
	return id(int64(v))
}

// Critério: só o Administrador cria, altera e remove turmas, disciplinas, alunos e
// vínculos. Toda rota de escrita de cadastro nega o professor, inclusive o vinculado.
func TestCadastroEscritaSoAdministrador(t *testing.T) {
	e := newAuthzEnv(t)
	prof := e.login(t, "prof.a") // vinculado à turma 1 + Matemática
	escritas := 0
	for _, r := range rotasDoServidor().rotas() {
		p := r.politica
		if p.publica || !p.exigeRecurso || p.recurso != authz.Cadastro {
			continue
		}
		method, path, _ := strings.Cut(r.pattern, " ")
		if method == http.MethodGet && p.acao != authz.Ler {
			t.Errorf("%s: GET com política de escrita", r.pattern)
		}
		if method != http.MethodGet && p.acao != authz.Escrever {
			t.Errorf("%s: escrita sem política de escrita", r.pattern)
		}
		if method != http.MethodGet {
			escritas++
		}
		// Os ids do caminho apontam para os dados do próprio professor.
		path = strings.NewReplacer("{turma}", id(e.turma1), "{disciplina}", id(e.mat),
			"{aluno}", "1", "{vinculo}", "1").Replace(path)
		code, erro := e.do(t, method, path, prof)
		if code != http.StatusForbidden || erro != "acesso_negado" {
			t.Errorf("professor %s %s = %d %q, want 403 acesso_negado", method, path, code, erro)
		}
	}
	// turmas, disciplinas, alunos (criar, alterar, remover) e vínculos (criar, remover)
	if escritas < 11 {
		t.Errorf("só %d rotas de escrita de cadastro; faltam rotas da A3b", escritas)
	}
}

func TestAdministradorGerenciaCadastros(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")

	code, turma := e.doJSON(t, "POST", "/turmas", `{"nome":"Turma 3C"}`, admin)
	if code != 201 || turma["nome"] != "Turma 3C" {
		t.Fatalf("criar turma: %d %v", code, turma)
	}
	tid := idDe(t, turma)
	if code, got := e.doJSON(t, "PUT", "/turmas/"+tid, `{"nome":"Turma 3D"}`, admin); code != 200 || got["nome"] != "Turma 3D" {
		t.Errorf("renomear turma: %d %v", code, got)
	}
	if code, got := e.doJSON(t, "GET", "/turmas/"+tid, "", admin); code != 200 || got["nome"] != "Turma 3D" {
		t.Errorf("ler turma: %d %v", code, got)
	}
	code, disc := e.doJSON(t, "POST", "/disciplinas", `{"nome":"Geografia"}`, admin)
	if code != 201 {
		t.Fatalf("criar disciplina: %d %v", code, disc)
	}
	did := idDe(t, disc)
	if code, got := e.doJSON(t, "PUT", "/disciplinas/"+did, `{"nome":"Geografia Geral"}`, admin); code != 200 || got["nome"] != "Geografia Geral" {
		t.Errorf("renomear disciplina: %d %v", code, got)
	}

	code, aluno := e.doJSON(t, "POST", "/turmas/"+tid+"/alunos", `{"nome":"Aluno Fictício","identificador":"01"}`, admin)
	if code != 201 || aluno["identificador"] != "01" {
		t.Fatalf("criar aluno: %d %v", code, aluno)
	}
	aid := idDe(t, aluno)
	if code, _ := e.doJSON(t, "POST", "/turmas/"+tid+"/alunos", `{"nome":"Outro Fictício","identificador":"01"}`, admin); code != 409 {
		t.Errorf("identificador repetido: %d, want 409", code)
	}
	if code, got := e.doJSON(t, "PUT", "/turmas/"+tid+"/alunos/"+aid, `{"nome":"Aluno Fictício","identificador":"02"}`, admin); code != 200 || got["identificador"] != "02" {
		t.Errorf("alterar aluno: %d %v", code, got)
	}
	// Aluno de outra turma pelo caminho errado: não encontrado.
	if code, _ := e.doJSON(t, "DELETE", "/turmas/"+id(e.turma1)+"/alunos/"+aid, "", admin); code != 404 {
		t.Errorf("remover aluno pela turma errada: %d, want 404", code)
	}

	code, prof := e.doJSON(t, "GET", "/professores", "", admin)
	if code != 200 || len(prof["professores"].([]any)) != 2 {
		t.Errorf("professores: %d %v", code, prof)
	}
	code, v := e.doJSON(t, "POST", "/vinculos",
		`{"professor_id":`+id(e.profA)+`,"turma_id":`+tid+`,"disciplina_id":`+did+`}`, admin)
	if code != 201 {
		t.Fatalf("criar vínculo: %d %v", code, v)
	}
	vid := idDe(t, v)
	if code, got := e.doJSON(t, "DELETE", "/turmas/"+tid, "", admin); code != 409 || got["erro"] != "em_uso" {
		t.Errorf("remover turma com vínculo: %d %v, want 409 em_uso", code, got)
	}
	if code, got := e.doJSON(t, "GET", "/vinculos", "", admin); code != 200 || len(got["vinculos"].([]any)) != 3 {
		t.Errorf("vínculos: %d %v", code, got)
	}
	for _, path := range []string{"/vinculos/" + vid, "/turmas/" + tid + "/alunos/" + aid, "/turmas/" + tid, "/disciplinas/" + did} {
		if code, got := e.doJSON(t, "DELETE", path, "", admin); code != 204 {
			t.Errorf("DELETE %s: %d %v", path, code, got)
		}
	}
	if code, _ := e.doJSON(t, "DELETE", "/turmas/"+tid, "", admin); code != 404 {
		t.Errorf("remover turma de novo: %d, want 404", code)
	}
}

func TestCadastroDadosInvalidos(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	casos := []struct{ method, path, body, erro string }{
		{"POST", "/turmas", `{"nome":""}`, "dados_invalidos"},
		{"POST", "/turmas", `{"nome":"Turma","extra":1}`, "requisicao_invalida"},
		{"POST", "/disciplinas", `{"nome":"` + strings.Repeat("x", 121) + `"}`, "dados_invalidos"},
		{"POST", "/turmas/" + id(e.turma1) + "/alunos", `{"nome":"Fictício"}`, "dados_invalidos"},
		{"POST", "/vinculos", `{"professor_id":` + id(e.admin) + `,"turma_id":` + id(e.turma1) + `,"disciplina_id":` + id(e.hist) + `}`, "referencia_invalida"},
		{"POST", "/vinculos", `{"professor_id":0,"turma_id":0,"disciplina_id":0}`, "referencia_invalida"},
		// Conteúdo depois do objeto não passa despercebido.
		{"POST", "/turmas", `{"nome":"A"}{"papel":"administrador"}`, "requisicao_invalida"},
		{"POST", "/turmas", `{"nome":"A"} []`, "requisicao_invalida"},
	}
	for _, c := range casos {
		code, got := e.doJSON(t, c.method, c.path, c.body, admin)
		if code != 400 || got["erro"] != c.erro {
			t.Errorf("%s %s %s = %d %v, want 400 %s", c.method, c.path, c.body, code, got, c.erro)
		}
	}
}

// Ids malformados dão 400 antes de qualquer consulta, para os dois papéis.
func TestCadastroIDsMalformados(t *testing.T) {
	e := newAuthzEnv(t)
	for _, quem := range []string{"prof.a", "admin.a"} {
		c := e.login(t, quem)
		for _, r := range []struct{ method, path string }{
			{"GET", "/turmas/abc"}, {"GET", "/turmas/0"}, {"GET", "/turmas/-1"},
			{"GET", "/turmas/9223372036854775808"}, {"GET", "/turmas/abc/alunos"},
			{"PUT", "/turmas/1/alunos/x"}, {"DELETE", "/turmas/1/alunos/0"},
			{"GET", "/disciplinas/1.5"}, {"DELETE", "/vinculos/-3"}, {"PUT", "/disciplinas/x"},
		} {
			if code, erro := e.do(t, r.method, r.path, c); code != 400 || erro != "requisicao_invalida" {
				t.Errorf("%s %s %s = %d %q, want 400 requisicao_invalida", quem, r.method, r.path, code, erro)
			}
		}
	}
}

// Auditoria: criar e remover vínculo e aluno registram quem fez (id do
// Administrador), sem nome de aluno no log.
func TestCadastroLogDeAuditoria(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	e.logs.Reset()
	_, v := e.doJSON(t, "POST", "/vinculos",
		`{"professor_id":`+id(e.profA)+`,"turma_id":`+id(e.turma2)+`,"disciplina_id":`+id(e.hist)+`}`, admin)
	e.doJSON(t, "DELETE", "/vinculos/"+idDe(t, v), "", admin)
	_, a := e.doJSON(t, "POST", "/turmas/"+id(e.turma1)+"/alunos", `{"nome":"Aluno Fictício Sigiloso","identificador":"01"}`, admin)
	e.doJSON(t, "DELETE", "/turmas/"+id(e.turma1)+"/alunos/"+idDe(t, a), "", admin)

	vistos := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(e.logs.String()), "\n") {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) != nil || m["msg"] == "http request" {
			continue
		}
		msg, _ := m["msg"].(string)
		vistos[msg] = true
		if m["usuario_id"] != float64(e.admin) || m["request_id"] == nil || m["request_id"] == "" {
			t.Errorf("evento %q sem usuario_id ou request_id: %v", msg, m)
		}
	}
	for _, msg := range []string{"vínculo criado", "vínculo removido", "aluno criado", "aluno removido"} {
		if !vistos[msg] {
			t.Errorf("log de auditoria sem %q; eventos: %v", msg, vistos)
		}
	}
	if strings.Contains(e.logs.String(), "Sigiloso") {
		t.Error("nome de aluno apareceu no log")
	}
}

// Critérios: um vínculo (turma + disciplina) aceita um único professor; um professor
// pode ter vários vínculos.
func TestHTTPVinculoUnicoEVariosPorProfessor(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	// turma 1 + Matemática já é do prof.a (fixture).
	code, got := e.doJSON(t, "POST", "/vinculos",
		`{"professor_id":`+id(e.profB)+`,"turma_id":`+id(e.turma1)+`,"disciplina_id":`+id(e.mat)+`}`, admin)
	if code != 409 || got["erro"] != "vinculo_existente" {
		t.Errorf("segundo professor: %d %v, want 409 vinculo_existente", code, got)
	}
	for _, v := range [][2]int64{{e.turma1, e.hist}, {e.turma2, e.hist}} {
		code, got := e.doJSON(t, "POST", "/vinculos",
			`{"professor_id":`+id(e.profA)+`,"turma_id":`+id(v[0])+`,"disciplina_id":`+id(v[1])+`}`, admin)
		if code != 201 {
			t.Errorf("vínculo extra do prof.a %v: %d %v", v, code, got)
		}
	}
	prof := e.login(t, "prof.a")
	if code, _ := e.do(t, "GET", "/turmas/"+id(e.turma2)+"/alunos", prof); code != 200 {
		t.Errorf("prof.a com vínculo novo na turma 2: %d, want 200", code)
	}
}

// Critério: o professor consulta somente os alunos das turmas a que está vinculado.
func TestProfessorConsultaSoAlunosDasSuasTurmas(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	for _, a := range []struct{ turma int64 }{{e.turma1}, {e.turma2}} {
		if code, got := e.doJSON(t, "POST", "/turmas/"+id(a.turma)+"/alunos",
			`{"nome":"Aluno Fictício da `+id(a.turma)+`","identificador":"01"}`, admin); code != 201 {
			t.Fatalf("aluno: %d %v", code, got)
		}
	}
	prof := e.login(t, "prof.a")
	code, got := e.doJSON(t, "GET", "/turmas/"+id(e.turma1)+"/alunos", "", prof)
	if code != 200 {
		t.Fatalf("alunos da própria turma: %d %v", code, got)
	}
	alunos := got["alunos"].([]any)
	if len(alunos) != 1 || alunos[0].(map[string]any)["nome"] != "Aluno Fictício da "+id(e.turma1) {
		t.Errorf("alunos da turma 1 = %v", alunos)
	}
	for _, path := range []string{
		"/turmas/" + id(e.turma2) + "/alunos", "/turmas/999999/alunos", "/turmas/" + id(e.turma2),
		"/turmas", "/disciplinas", "/vinculos", "/professores", "/disciplinas/" + id(e.hist),
	} {
		if code, erro := e.do(t, "GET", path, prof); code != 403 || erro != "acesso_negado" {
			t.Errorf("prof.a GET %s = %d %q, want 403", path, code, erro)
		}
	}
	for _, path := range []string{"/turmas/" + id(e.turma1), "/disciplinas/" + id(e.mat)} {
		if code, _ := e.do(t, "GET", path, prof); code != 200 {
			t.Errorf("prof.a GET %s = %d, want 200", path, code)
		}
	}
}

// Critério: remover vínculo tira o acesso do professor na próxima requisição.
func TestRemoverVinculoTiraAcessoNaProximaRequisicao(t *testing.T) {
	e := newAuthzEnv(t)
	admin, prof := e.login(t, "admin.a"), e.login(t, "prof.a")
	path := "/turmas/" + id(e.turma1) + "/alunos"
	if code, _ := e.do(t, "GET", path, prof); code != 200 {
		t.Fatalf("antes: %d", code)
	}
	_, lista := e.doJSON(t, "GET", "/vinculos", "", admin)
	var vid string
	for _, v := range lista["vinculos"].([]any) {
		m := v.(map[string]any)
		if int64(m["professor"].(map[string]any)["id"].(float64)) == e.profA {
			vid = idDe(t, m)
		}
	}
	if code, _ := e.doJSON(t, "DELETE", "/vinculos/"+vid, "", admin); code != 204 {
		t.Fatalf("remover vínculo: %d", code)
	}
	if code, erro := e.do(t, "GET", path, prof); code != 403 || erro != "acesso_negado" {
		t.Errorf("depois de remover o vínculo: %d %q, want 403", code, erro)
	}
}

// chavesProibidas: conteúdo de prova (regra 2 e premissa "Escopo largo de Turma e
// Disciplina"). Nenhuma resposta de cadastro pode trazer chave com esses trechos.
var chavesProibidas = []string{"prova", "nota", "leitura", "gabarito", "resposta", "questao", "material"}

func coletarChaves(v any, out *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, vv := range x {
			*out = append(*out, k)
			coletarChaves(vv, out)
		}
	case []any:
		for _, vv := range x {
			coletarChaves(vv, out)
		}
	}
}

// Critério: o Administrador gerencia os cadastros, mas não vê conteúdo de prova; e
// as respostas de Turma e Disciplina nunca carregam provas, notas ou leituras.
func TestRespostasDeCadastroSemConteudoDeProva(t *testing.T) {
	e := newAuthzEnv(t)
	admin, prof := e.login(t, "admin.a"), e.login(t, "prof.a")
	if code, _ := e.doJSON(t, "POST", "/turmas/"+id(e.turma1)+"/alunos", `{"nome":"Aluno Fictício","identificador":"01"}`, admin); code != 201 {
		t.Fatal("aluno")
	}
	// Chaves exatas permitidas em cada resposta.
	casos := []struct {
		quem  *http.Cookie
		path  string
		chave []string
	}{
		{admin, "/turmas", []string{"turmas", "id", "nome"}},
		{admin, "/turmas/" + id(e.turma1), []string{"id", "nome"}},
		{prof, "/turmas/" + id(e.turma1), []string{"id", "nome"}},
		{admin, "/disciplinas", []string{"disciplinas", "id", "nome"}},
		{admin, "/disciplinas/" + id(e.mat), []string{"id", "nome"}},
		{prof, "/disciplinas/" + id(e.mat), []string{"id", "nome"}},
		{admin, "/turmas/" + id(e.turma1) + "/alunos", []string{"alunos", "id", "turma_id", "nome", "identificador"}},
		{prof, "/turmas/" + id(e.turma1) + "/alunos", []string{"alunos", "id", "turma_id", "nome", "identificador"}},
		{admin, "/professores", []string{"professores", "id", "usuario"}},
		{admin, "/vinculos", []string{"vinculos", "id", "professor", "turma", "disciplina", "usuario", "nome"}},
	}
	for _, c := range casos {
		code, got := e.doJSON(t, "GET", c.path, "", c.quem)
		if code != 200 {
			t.Errorf("GET %s: %d %v", c.path, code, got)
			continue
		}
		var chaves []string
		coletarChaves(got, &chaves)
		for _, k := range chaves {
			if !slices.Contains(c.chave, k) {
				t.Errorf("GET %s: chave inesperada %q", c.path, k)
			}
			for _, p := range chavesProibidas {
				if strings.Contains(strings.ToLower(k), p) {
					t.Errorf("GET %s: chave %q parece conteúdo de prova", c.path, k)
				}
			}
		}
	}
	// E nenhuma rota registrada abre conteúdo de prova ao Administrador.
	adm := authz.Sujeito{UsuarioID: e.admin, Papel: authz.Administrador}
	for _, r := range rotasDoServidor().rotas() {
		p := r.politica
		if p.exigeRecurso && p.recurso.ConteudoDeProva() && authz.Autorizar(adm, p.acao, p.recurso, authz.Alvo{TurmaID: 1, DisciplinaID: 1}) == nil {
			t.Errorf("%s abre conteúdo de prova ao Administrador", r.pattern)
		}
	}
}

// Teste de contrato (premissa "Escopo largo de Turma e Disciplina"): os esquemas
// Turma e Disciplina do openapi.yaml são fechados e só têm id e nome.
func TestContratoTurmaEDisciplinaFechados(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, nome := range []string{"Turma", "Disciplina"} {
		bloco := esquemaDoContrato(string(raw), nome)
		if bloco == "" {
			t.Errorf("openapi.yaml sem o esquema %s", nome)
			continue
		}
		if !strings.Contains(bloco, "additionalProperties: false") {
			t.Errorf("esquema %s deveria ter additionalProperties: false", nome)
		}
		var props []string
		dentro := false
		for _, l := range strings.Split(bloco, "\n") {
			switch {
			case l == "      properties:":
				dentro = true
			case dentro && strings.HasPrefix(l, "        ") && !strings.HasPrefix(l, "         ") && strings.HasSuffix(l, ":"):
				props = append(props, strings.TrimSuffix(strings.TrimSpace(l), ":"))
			case dentro && !strings.HasPrefix(l, "        "):
				dentro = false
			}
		}
		slices.Sort(props)
		if !slices.Equal(props, []string{"id", "nome"}) {
			t.Errorf("esquema %s tem propriedades %v, want [id nome]", nome, props)
		}
	}
}

// esquemaDoContrato devolve o bloco de components/schemas/<nome> (indentação de 4).
func esquemaDoContrato(spec, nome string) string {
	spec = strings.ReplaceAll(spec, "\r", "")
	inicio := strings.Index(spec, "\n    "+nome+":\n")
	if inicio < 0 {
		return ""
	}
	resto := spec[inicio+1:]
	linhas := strings.Split(resto, "\n")
	out := []string{linhas[0]}
	for _, l := range linhas[1:] {
		if l != "" && !strings.HasPrefix(l, "      ") {
			break
		}
		out = append(out, l)
	}
	return strings.Join(out, "\n")
}
