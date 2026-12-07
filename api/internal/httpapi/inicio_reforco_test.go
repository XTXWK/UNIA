package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

// Sugestões não bloqueantes da revisão de segurança da A4 (PR #8).

// Sem banco: cada rota de /inicio/* exige Ler no recurso do seu papel, e a regra
// da política concede só a esse papel (o outro é negado antes do handler).
func TestInicioPoliticaDasRotas(t *testing.T) {
	want := map[string]struct {
		recurso authz.Recurso
		papel   authz.Papel
	}{
		"GET /inicio/professor":     {authz.InicioProfessor, authz.Professor},
		"GET /inicio/administrador": {authz.InicioAdministrador, authz.Administrador},
	}
	vistas := 0
	for _, r := range rotasDoServidor().rotas() {
		w, ok := want[r.pattern]
		if !ok {
			continue
		}
		vistas++
		p := r.politica
		if p.publica || !p.exigeRecurso || p.recurso != w.recurso || p.acao != authz.Ler {
			t.Errorf("%s: política = %+v, want exige(Ler, %v)", r.pattern, p, w.recurso)
			continue
		}
		for _, papel := range authz.Papeis() {
			// Um professor com vínculo não ganha o resumo do Administrador.
			sj := authz.Sujeito{UsuarioID: 1, Papel: papel}
			if papel == authz.Professor {
				sj.Vinculos = []authz.Vinculo{{TurmaID: 1, DisciplinaID: 1}}
			}
			for _, acao := range authz.Acoes() {
				err := authz.Autorizar(sj, acao, p.recurso, authz.Alvo{})
				permitido := papel == w.papel && acao == authz.Ler
				if (err == nil) != permitido {
					t.Errorf("%s: %v %v → err %v, want permitido=%v", r.pattern, papel, acao, err, permitido)
				}
			}
		}
	}
	if vistas != len(want) {
		t.Fatalf("rotas de /inicio/* registradas: %d, want %d", vistas, len(want))
	}
}

// Sem banco: se o sujeito faltar no contexto (erro de montagem, a política sempre
// o coloca), os handlers de /inicio/* respondem 500 genérico com log, como
// /eu/turmas, e não 403 silencioso.
func TestInicioSemSujeitoErroInternoComLog(t *testing.T) {
	var logs bytes.Buffer
	h := inicioHandlers{logger: slog.New(slog.NewJSONHandler(&logs, nil))}
	for path, fn := range map[string]http.HandlerFunc{
		"/inicio/professor":     h.professor,
		"/inicio/administrador": h.administrador,
	} {
		logs.Reset()
		rec := httptest.NewRecorder()
		fn(rec, httptest.NewRequest("GET", path, nil))
		var body struct {
			Erro string `json:"erro"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusInternalServerError || body.Erro != "erro_interno" {
			t.Errorf("%s sem sujeito: %d %q, want 500 erro_interno", path, rec.Code, body.Erro)
		}
		if bytes.Contains(rec.Body.Bytes(), []byte("subject")) {
			t.Errorf("%s sem sujeito: detalhe vazou no corpo: %s", path, rec.Body.String())
		}
		if !bytes.Contains(logs.Bytes(), []byte("subject missing")) || !bytes.Contains(logs.Bytes(), []byte(`"level":"ERROR"`)) {
			t.Errorf("%s sem sujeito: log = %s, want erro com o motivo", path, logs.String())
		}
	}
}

// Sem banco: papel errado que chegue ao handler (a política já nega antes) recebe
// 403 acesso_negado sem tocar no store (nil aqui).
func TestInicioPapelErradoNoHandler(t *testing.T) {
	h := inicioHandlers{logger: discardLogger()}
	for path, c := range map[string]struct {
		fn    http.HandlerFunc
		papel authz.Papel
	}{
		"/inicio/professor":     {h.professor, authz.Administrador},
		"/inicio/administrador": {h.administrador, authz.Professor},
	} {
		req := httptest.NewRequest("GET", path, nil)
		req = req.WithContext(context.WithValue(req.Context(), sujeitoKey{}, authz.Sujeito{UsuarioID: 1, Papel: c.papel}))
		rec := httptest.NewRecorder()
		c.fn(rec, req)
		var body struct {
			Erro string `json:"erro"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusForbidden || body.Erro != "acesso_negado" {
			t.Errorf("%s com %v: %d %q, want 403 acesso_negado", path, c.papel, rec.Code, body.Erro)
		}
	}
}

// Dados de aluno e de cadastro nunca ficam em cache, nem na negação.
func TestInicioSemCache(t *testing.T) {
	e := newAuthzEnv(t)
	prof, admin := e.login(t, "prof.a"), e.login(t, "admin.a")
	casos := []struct {
		quem string
		ck   *http.Cookie
		path string
		want int
	}{
		{"prof.a", prof, "/inicio/professor", 200},
		{"prof.a", prof, "/inicio/administrador", 403},
		{"admin.a", admin, "/inicio/administrador", 200},
		{"admin.a", admin, "/inicio/professor", 403},
		{"sem sessão", nil, "/inicio/professor", 401},
		{"sem sessão", nil, "/inicio/administrador", 401},
	}
	for _, c := range casos {
		req := httptest.NewRequest("GET", c.path, nil)
		req.RemoteAddr = "203.0.113.9:40000"
		if c.ck != nil {
			req.AddCookie(c.ck)
		}
		rec := httptest.NewRecorder()
		e.h.ServeHTTP(rec, req)
		if rec.Code != c.want {
			t.Errorf("%s em %s: status %d, want %d", c.quem, c.path, rec.Code, c.want)
		}
		if got := rec.Header().Get("Cache-Control"); got != "no-store" {
			t.Errorf("%s em %s: Cache-Control = %q (status %d), want no-store", c.quem, c.path, got, rec.Code)
		}
	}
}

// /inicio/professor e /eu/turmas têm o mesmo escopo: os mesmos pares turma +
// disciplina, e total_alunos igual ao número de alunos listados na turma.
func TestInicioProfessorIgualAMinhasTurmas(t *testing.T) {
	e := newAuthzEnv(t)
	admin := e.login(t, "admin.a")
	for turma, idents := range map[int64][]string{e.turma1: {"01", "02", "03"}, e.turma2: {"01"}} {
		for _, ident := range idents {
			if code, got := e.doJSON(t, "POST", "/turmas/"+id(turma)+"/alunos",
				`{"nome":"Aluno Fictício `+ident+`","identificador":"`+ident+`"}`, admin); code != 201 {
				t.Fatalf("aluno: %d %v", code, got)
			}
		}
	}
	// Turma dividida: prof.b também leciona História na turma 1 de prof.a.
	if code, got := e.doJSON(t, "POST", "/vinculos", `{"professor_id":`+id(e.profB)+`,"turma_id":`+id(e.turma1)+
		`,"disciplina_id":`+id(e.hist)+`}`, admin); code != 201 {
		t.Fatalf("vínculo: %d %v", code, got)
	}

	type par struct{ turma, disciplina int64 }
	for _, quem := range []string{"prof.a", "prof.b"} {
		ck := e.login(t, quem)

		var deMinhas []par
		alunosDa := map[int64]int{}
		for _, tm := range e.minhasTurmas(t, ck) {
			turma := int64(tm["id"].(float64))
			alunosDa[turma] = len(tm["alunos"].([]any))
			for _, d := range tm["disciplinas"].([]any) {
				deMinhas = append(deMinhas, par{turma, int64(d.(map[string]any)["id"].(float64))})
			}
		}

		code, got := e.doJSON(t, "GET", "/inicio/professor", "", ck)
		if code != 200 {
			t.Fatalf("%s: /inicio/professor %d %v", quem, code, got)
		}
		var doInicio []par
		for _, v := range got["vinculos"].([]any) {
			m := v.(map[string]any)
			turma := int64(m["turma"].(map[string]any)["id"].(float64))
			doInicio = append(doInicio, par{turma, int64(m["disciplina"].(map[string]any)["id"].(float64))})
			if total := int(m["total_alunos"].(float64)); total != alunosDa[turma] {
				t.Errorf("%s: turma %d com total_alunos %d, mas /eu/turmas lista %d alunos", quem, turma, total, alunosDa[turma])
			}
		}

		cmp := func(a, b par) int {
			if a.turma != b.turma {
				return int(a.turma - b.turma)
			}
			return int(a.disciplina - b.disciplina)
		}
		slices.SortFunc(deMinhas, cmp)
		slices.SortFunc(doInicio, cmp)
		if len(deMinhas) == 0 || !slices.Equal(deMinhas, doInicio) {
			t.Errorf("%s: pares de /eu/turmas %v ≠ pares de /inicio/professor %v", quem, deMinhas, doInicio)
		}
	}
}

// O papel é lido a cada requisição: trocado no banco, vale na próxima requisição
// da mesma sessão nas rotas livres (/inicio/* e /eu/turmas), nos dois sentidos.
func TestInicioTrocaDePapelValeNaProximaRequisicao(t *testing.T) {
	e := newAuthzEnv(t)
	ck := e.login(t, "prof.a")
	conferir := func(fase string, want map[string]int) {
		t.Helper()
		for path, code := range want {
			if got, erro := e.do(t, "GET", path, ck); got != code {
				t.Errorf("%s, %s: %d %q, want %d", fase, path, got, erro, code)
			}
		}
	}
	comoProfessor := map[string]int{"/inicio/professor": 200, "/eu/turmas": 200, "/inicio/administrador": 403}
	comoAdministrador := map[string]int{"/inicio/professor": 403, "/eu/turmas": 403, "/inicio/administrador": 200}

	conferir("professor", comoProfessor)
	// O banco recusa promover professor vinculado: tira os vínculos antes.
	if _, err := e.db.Exec(context.Background(), `DELETE FROM vinculos WHERE professor_id = $1`, e.profA); err != nil {
		t.Fatal(err)
	}
	papeis := authz.NewStore(e.db)
	if err := papeis.DefinirPapel(context.Background(), "prof.a", authz.Administrador); err != nil {
		t.Fatal(err)
	}
	conferir("promovido a Administrador", comoAdministrador)
	if err := papeis.DefinirPapel(context.Background(), "prof.a", authz.Professor); err != nil {
		t.Fatal(err)
	}
	conferir("rebaixado a professor", comoProfessor)
}
