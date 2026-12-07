package httpapi

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

// Critério: cada papel recebe só o que a sua tela precisa. Cada resumo é de um
// papel só; o outro papel recebe 403, decidido pela política central.
func TestInicioCadaPapelSoOSeu(t *testing.T) {
	e := newAuthzEnv(t)
	prof, admin := e.login(t, "prof.a"), e.login(t, "admin.a")
	casos := []struct {
		nome, path string
		quem       string
		want       int
	}{
		{"professor no seu", "/inicio/professor", "prof", 200},
		{"professor no do administrador", "/inicio/administrador", "prof", 403},
		{"administrador no seu", "/inicio/administrador", "admin", 200},
		{"administrador no do professor", "/inicio/professor", "admin", 403},
	}
	for _, c := range casos {
		ck := prof
		if c.quem == "admin" {
			ck = admin
		}
		if code, erro := e.do(t, "GET", c.path, ck); code != c.want {
			t.Errorf("%s: %d %q, want %d", c.nome, code, erro, c.want)
		}
	}
	for _, path := range []string{"/inicio/professor", "/inicio/administrador"} {
		if code, _ := e.do(t, "GET", path, nil); code != 401 {
			t.Errorf("%s sem sessão: %d, want 401", path, code)
		}
	}
}

// O professor vê só os próprios vínculos, com o total de alunos de cada turma.
func TestInicioProfessorSoOsPropriosVinculos(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	for _, ident := range []string{"01", "02"} {
		if code, _ := e.doJSON(t, "POST", "/turmas/"+id(e.turma1)+"/alunos", `{"nome":"Aluno Fictício","identificador":"`+ident+`"}`, admin); code != 201 {
			t.Fatal("aluno")
		}
	}
	for quem, want := range map[string]struct {
		turma int64
		total float64
	}{"prof.a": {e.turma1, 2}, "prof.b": {e.turma2, 0}} {
		code, got := e.doJSON(t, "GET", "/inicio/professor", "", e.login(t, quem))
		if code != 200 {
			t.Fatalf("%s: %d %v", quem, code, got)
		}
		vs := got["vinculos"].([]any)
		if len(vs) != 1 {
			t.Fatalf("%s: vínculos = %v, want 1 (só o próprio)", quem, vs)
		}
		v := vs[0].(map[string]any)
		if v["turma"].(map[string]any)["id"] != float64(want.turma) || v["total_alunos"] != want.total {
			t.Errorf("%s: vínculo = %v, want turma %d com %v alunos", quem, v, want.turma, want.total)
		}
	}
}

// Critérios: cada papel recebe só o que a sua tela precisa, e o resumo do
// Administrador não contém conteúdo de prova (só contagens de cadastro).
func TestInicioRespostasFechadas(t *testing.T) {
	e := newAuthzEnv(t)
	casos := []struct {
		quem, path string
		chaves     []string
	}{
		{"prof.a", "/inicio/professor", []string{"vinculos", "id", "turma", "disciplina", "nome", "total_alunos"}},
		{"admin.a", "/inicio/administrador", []string{
			"turmas", "disciplinas", "alunos", "professores", "vinculos",
			"professores_sem_vinculo", "professores_nao_confirmados", "turmas_sem_vinculo",
		}},
	}
	for _, c := range casos {
		code, got := e.doJSON(t, "GET", c.path, "", e.login(t, c.quem))
		if code != 200 {
			t.Fatalf("%s: %d %v", c.path, code, got)
		}
		var chaves []string
		coletarChaves(got, &chaves)
		for _, k := range chaves {
			if !slices.Contains(c.chaves, k) {
				t.Errorf("%s: chave inesperada %q", c.path, k)
			}
			for _, p := range chavesProibidas {
				if strings.Contains(k, p) {
					t.Errorf("%s: chave %q parece conteúdo de prova", c.path, k)
				}
			}
		}
		if c.quem == "admin.a" {
			for k, v := range got {
				if _, ok := v.(float64); !ok {
					t.Errorf("resumo do Administrador: %q = %v, want só números", k, v)
				}
			}
		}
	}
	// Os recursos da tela inicial não são conteúdo de prova (a trava do
	// Administrador continua só em Prova, e o resumo dele não depende disso).
	for _, r := range []authz.Recurso{authz.InicioProfessor, authz.InicioAdministrador} {
		if r.ConteudoDeProva() {
			t.Errorf("%v marcado como conteúdo de prova", r)
		}
	}
}

// Critério: rotas descritas no openapi.yaml (TestRotasIguaisAoContrato confere as
// rotas); aqui, que os esquemas das respostas são fechados.
func TestContratoInicioFechado(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	spec := string(raw)
	for _, want := range []string{"/inicio/professor:", "/inicio/administrador:"} {
		if !strings.Contains(spec, want) {
			t.Errorf("openapi.yaml sem %s", want)
		}
	}
	for _, nome := range []string{"InicioProfessor", "VinculoDoProfessor", "InicioAdministrador"} {
		bloco := esquemaDoContrato(spec, nome)
		if bloco == "" || !strings.Contains(bloco, "additionalProperties: false") {
			t.Errorf("esquema %s ausente ou aberto (falta additionalProperties: false)", nome)
		}
	}
}

// Parâmetros forjados são ignorados: o resumo é sempre de quem chama, e remover um
// vínculo some do resumo já na próxima requisição.
func TestInicioProfessorIgnoraParametrosEVinculoRemovido(t *testing.T) {
	e := newAuthzEnv(t)
	profB := e.login(t, "prof.b")
	code, got := e.doJSON(t, "GET", "/inicio/professor?professor_id="+id(e.profA)+"&usuario=prof.a", "", profB)
	if code != 200 {
		t.Fatalf("%d %v", code, got)
	}
	vs := got["vinculos"].([]any)
	if len(vs) != 1 || vs[0].(map[string]any)["turma"].(map[string]any)["id"] != float64(e.turma2) {
		t.Errorf("prof.b com parâmetros do prof.a: %v, want só a turma 2", vs)
	}

	admin, profA := e.login(t, "admin.a"), e.login(t, "prof.a")
	_, lista := e.doJSON(t, "GET", "/vinculos", "", admin)
	for _, v := range lista["vinculos"].([]any) {
		m := v.(map[string]any)
		if m["professor"].(map[string]any)["id"] == float64(e.profA) {
			if code, _ := e.doJSON(t, "DELETE", "/vinculos/"+idDe(t, m), "", admin); code != 204 {
				t.Fatalf("remover vínculo: %d", code)
			}
		}
	}
	if code, got := e.doJSON(t, "GET", "/inicio/professor", "", profA); code != 200 || len(got["vinculos"].([]any)) != 0 {
		t.Errorf("depois de remover o vínculo: %d %v, want lista vazia", code, got)
	}
}
