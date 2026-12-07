package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
)

func rotaProvas(turma, disciplina int64) string {
	return "/turmas/" + id(turma) + "/disciplinas/" + id(disciplina) + "/provas"
}

func novaProvaJSON(materialID string) string {
	return `{"tipo": "prova", "titulo": "Prova fictícia de frações", "materiais": [` + materialID + `],
	         "parametros": {"questoes": [{"tipo": "objetiva", "quantidade": 2, "alternativas": 4, "pontos": 1},
	                                     {"tipo": "discursiva", "quantidade": 1, "pontos": 2.5}]}}`
}

const edicaoJSON = `{"titulo": "Prova revisada", "questoes": [
  {"tipo": "objetiva", "enunciado": "Quanto é 1/3 + 1/3?", "alternativas": ["2/3", "2/6", "1"], "gabarito": 0, "pontos": 2},
  {"tipo": "discursiva", "enunciado": "Some 1/2 e 1/5.", "criterio": "Resultado 7/10.", "pontos": 3}]}`

const resultadoWorkerJSON = `{"modelo": "modelo-ficticio/v1", "versao_prompt": "draft_exam/v1", "questoes": [
  {"tipo": "objetiva", "enunciado": "Quanto é 1/2 + 1/4?", "alternativas": ["1/4", "3/4"], "gabarito": 1, "pontos": 1},
  {"tipo": "discursiva", "enunciado": "Explique.", "criterio": "Cita denominador comum.", "pontos": 2.5}]}`

// provaDeA cria, como prof.a, uma prova na turma 1 + Matemática e devolve o id.
func (e *authzEnv) provaDeA(t *testing.T) string {
	t.Helper()
	mid := e.materialDeA(t)
	code, got := e.doJSON(t, "POST", rotaProvas(e.turma1, e.mat), novaProvaJSON(mid), e.login(t, "prof.a"))
	if code != 201 {
		t.Fatalf("criar prova de prova.a: %d %v", code, got)
	}
	return idDe(t, got)
}

// simularWorker grava no job da prova o que o worker gravaria.
func (e *authzEnv) simularWorker(t *testing.T, provaID, status, result string) {
	t.Helper()
	var r any
	if result != "" {
		r = result
	}
	if _, err := e.db.Exec(context.Background(),
		`UPDATE jobs SET status = $2, result = $3::jsonb WHERE id = (SELECT rascunho_job_id FROM provas WHERE id = $1)`,
		provaID, status, r); err != nil {
		t.Fatalf("simular worker: %v", err)
	}
}

func (e *authzEnv) qrToken(t *testing.T, provaID string) string {
	t.Helper()
	var tok string
	if err := e.db.QueryRow(context.Background(), `SELECT qr_token FROM provas WHERE id = $1`, provaID).Scan(&tok); err != nil {
		t.Fatal(err)
	}
	return tok
}

// Matriz papel x recurso das rotas de prova: só o professor com o vínculo exato da
// turma + disciplina; o Administrador nunca (regra 2).
func TestProvasAutorizacao(t *testing.T) {
	e := newAuthzEnv(t)
	e.professorCom(t, "prof.c", e.turma1, e.hist) // mesma turma, outra disciplina
	pid := e.provaDeA(t)
	e.simularWorker(t, pid, "failed", "") // geração terminada: rascunho editável
	mid := e.materialDeA(t)
	cookies := map[string]*http.Cookie{
		"prof.a": e.login(t, "prof.a"), "prof.b": e.login(t, "prof.b"),
		"prof.c": e.login(t, "prof.c"), "admin.a": e.login(t, "admin.a"), "anonimo": nil,
	}
	lista := rotaProvas(e.turma1, e.mat)
	type req struct{ method, path, body string }
	rotas := []req{
		{"GET", lista, ""},
		{"POST", lista, novaProvaJSON(mid)},
		{"GET", "/provas/" + pid, ""},
		{"PUT", "/provas/" + pid, edicaoJSON},
		{"POST", "/provas/" + pid + "/copiar", "{}"},
		{"POST", "/provas/" + pid + "/confirmar", "{}"},
	}
	// Negados primeiro (não mudam nada); depois o dono, na ordem acima.
	for _, quem := range []string{"anonimo", "prof.b", "prof.c", "admin.a"} {
		for _, r := range rotas {
			code, got := e.doJSON(t, r.method, r.path, r.body, cookies[quem])
			want, erro := 403, "acesso_negado"
			if quem == "anonimo" {
				want, erro = 401, "nao_autenticado"
			}
			if code != want || got["erro"] != erro {
				t.Errorf("%s %s %s: %d %v, want %d %s", quem, r.method, r.path, code, got, want, erro)
			}
		}
	}
	donos := []int{200, 201, 200, 200, 201, 200}
	for i, r := range rotas {
		if strings.HasSuffix(r.path, "/confirmar") {
			r.body = e.versaoJSON(t, pid, cookies["prof.a"])
		}
		if code, got := e.doJSON(t, r.method, r.path, r.body, cookies["prof.a"]); code != donos[i] {
			t.Errorf("prof.a %s %s: %d %v, want %d", r.method, r.path, code, got, donos[i])
		}
	}
	// Prova inexistente: o mesmo 403 de uma prova alheia; id malformado: 400.
	for _, r := range []req{
		{"GET", "/provas/999999", ""}, {"PUT", "/provas/999999", edicaoJSON},
		{"POST", "/provas/999999/confirmar", "{}"}, {"POST", "/provas/999999/copiar", "{}"},
	} {
		if code, got := e.doJSON(t, r.method, r.path, r.body, cookies["prof.a"]); code != 403 || got["erro"] != "acesso_negado" {
			t.Errorf("%s %s: %d %v, want 403", r.method, r.path, code, got)
		}
	}
	for _, p := range []string{"/provas/abc", "/provas/0", "/provas/-1"} {
		if code, _ := e.doJSON(t, "GET", p, "", cookies["prof.a"]); code != 400 {
			t.Errorf("GET %s: %d, want 400", p, code)
		}
	}
	// Toda rota de prova usa o recurso Prova, com ação de leitura só no GET.
	n := 0
	for _, r := range rotasDoServidor().rotas() {
		if !strings.Contains(r.pattern, "/provas") {
			continue
		}
		n++
		method, _, _ := strings.Cut(r.pattern, " ")
		wantAcao := authz.Escrever
		if method == http.MethodGet {
			wantAcao = authz.Ler
		}
		if !r.politica.exigeRecurso || r.politica.recurso != authz.Prova || r.politica.acao != wantAcao {
			t.Errorf("%s: política %+v", r.pattern, r.politica)
		}
	}
	if n != len(rotas) {
		t.Errorf("rotas de prova = %d, want %d", n, len(rotas))
	}
}

// Fluxo dos critérios pela API: criar grava o job, o resultado do worker vira
// rascunho editável, confirmar torna imutável, copiar gera novo QR.
func TestFluxoDaProvaHTTP(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	pid := e.provaDeA(t)

	var tipo, status string
	if err := e.db.QueryRow(context.Background(),
		`SELECT j.tipo, j.status FROM jobs j JOIN provas p ON p.rascunho_job_id = j.id WHERE p.id = $1`, pid).
		Scan(&tipo, &status); err != nil || tipo != "draft_exam" || status != "pending" {
		t.Fatalf("job da prova: %s %s %v", tipo, status, err)
	}
	code, got := e.doJSON(t, "GET", "/provas/"+pid, "", c)
	if code != 200 || got["geracao"] != "pendente" || got["status"] != "rascunho" {
		t.Errorf("GET pendente: %d %v", code, got)
	}
	if code, got := e.doJSON(t, "PUT", "/provas/"+pid, edicaoJSON, c); code != 409 || got["erro"] != "rascunho_em_geracao" {
		t.Errorf("PUT em geração: %d %v", code, got)
	}

	e.simularWorker(t, pid, "done", resultadoWorkerJSON)
	code, got = e.doJSON(t, "GET", "/provas/"+pid, "", c)
	qs, _ := got["questoes"].([]any)
	if code != 200 || got["geracao"] != "concluida" || got["status"] != "rascunho" || len(qs) != 2 ||
		got["ia_modelo"] != "modelo-ficticio/v1" || got["ia_versao_prompt"] != "draft_exam/v1" {
		t.Fatalf("GET depois do worker: %d %v", code, got)
	}
	q0, _ := qs[0].(map[string]any)
	if q0["tipo"] != "objetiva" || q0["gabarito"] != float64(1) || q0["criterio"] != nil {
		t.Errorf("questão objetiva = %v", q0)
	}
	if code, got := e.doJSON(t, "PUT", "/provas/"+pid, edicaoJSON, c); code != 200 || got["titulo"] != "Prova revisada" {
		t.Errorf("PUT: %d %v", code, got)
	}
	code, got = e.doJSON(t, "GET", rotaProvas(e.turma1, e.mat), "", c)
	ps, _ := got["provas"].([]any)
	if code != 200 || len(ps) != 1 {
		t.Fatalf("listar: %d %v", code, got)
	}
	if p0, _ := ps[0].(map[string]any); p0["total_questoes"] != float64(2) || p0["questoes"] != nil {
		t.Errorf("resumo = %v", p0)
	}

	versao := e.versaoJSON(t, pid, c)
	if code, got := e.doJSON(t, "POST", "/provas/"+pid+"/confirmar", versao, c); code != 200 || got["status"] != "confirmada" {
		t.Errorf("confirmar: %d %v", code, got)
	}
	if code, got := e.doJSON(t, "PUT", "/provas/"+pid, edicaoJSON, c); code != 409 || got["erro"] != "prova_confirmada" {
		t.Errorf("PUT após confirmar: %d %v", code, got)
	}
	if code, got := e.doJSON(t, "POST", "/provas/"+pid+"/confirmar", versao, c); code != 409 || got["erro"] != "prova_confirmada" {
		t.Errorf("confirmar de novo: %d %v", code, got)
	}

	code, got = e.doJSON(t, "POST", "/provas/"+pid+"/copiar", "", c)
	if code != 201 || got["status"] != "rascunho" || got["geracao"] != "sem_ia" || got["copiada_de"] != float64(mustAtoi(t, pid)) {
		t.Fatalf("copiar: %d %v", code, got)
	}
	cid := idDe(t, got)
	if cid == pid || e.qrToken(t, cid) == e.qrToken(t, pid) {
		t.Errorf("cópia %s deveria ter id e token novos", cid)
	}
	if code, _ := e.doJSON(t, "PUT", "/provas/"+cid, edicaoJSON, c); code != 200 {
		t.Errorf("PUT na cópia: %d", code)
	}
}

// versaoJSON lê a prova como o front leria e devolve o corpo da confirmação com
// o atualizado_em recebido, sem mexer no texto.
func (e *authzEnv) versaoJSON(t *testing.T, provaID string, c *http.Cookie) string {
	t.Helper()
	code, got := e.doJSON(t, "GET", "/provas/"+provaID, "", c)
	v, ok := got["atualizado_em"].(string)
	if code != 200 || !ok {
		t.Fatalf("GET /provas/%s: %d %v", provaID, code, got)
	}
	return `{"atualizado_em":"` + v + `"}`
}

// Critério (versão na confirmação): sem atualizado_em, 400; com uma versão que
// não é a atual (a prova foi editada em outra aba), 409 versao_desatualizada e a
// prova segue rascunho; com a versão atual, confirma.
func TestConfirmarExigeVersaoHTTP(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	pid := e.provaDeA(t)
	e.simularWorker(t, pid, "done", resultadoWorkerJSON)
	antiga := e.versaoJSON(t, pid, c)
	if code, got := e.doJSON(t, "PUT", "/provas/"+pid, edicaoJSON, c); code != 200 {
		t.Fatalf("PUT: %d %v", code, got)
	}
	confirmar := "/provas/" + pid + "/confirmar"
	for _, tc := range []struct{ body, erro string }{
		{"{}", "dados_invalidos"},
		{`{"atualizado_em":null}`, "dados_invalidos"},
		{"", "requisicao_invalida"},
		{`{"atualizado_em":"ontem"}`, "requisicao_invalida"},
		{`{"atualizado_em":1}`, "requisicao_invalida"},
		{`{"atualizado_em":"2026-12-05T00:00:00Z","x":1}`, "requisicao_invalida"},
	} {
		if code, got := e.doJSON(t, "POST", confirmar, tc.body, c); code != 400 || got["erro"] != tc.erro {
			t.Errorf("confirmar com %q: %d %v, want 400 %s", tc.body, code, got, tc.erro)
		}
	}
	for _, body := range []string{antiga, `{"atualizado_em":"2026-12-05T00:00:00Z"}`} {
		if code, got := e.doJSON(t, "POST", confirmar, body, c); code != 409 || got["erro"] != "versao_desatualizada" {
			t.Errorf("confirmar com %s: %d %v, want 409 versao_desatualizada", body, code, got)
		}
	}
	if code, got := e.doJSON(t, "GET", "/provas/"+pid, "", c); code != 200 || got["status"] != "rascunho" {
		t.Errorf("confirmação recusada mudou a prova: %d %v", code, got)
	}
	if code, got := e.doJSON(t, "POST", confirmar, e.versaoJSON(t, pid, c), c); code != 200 || got["status"] != "confirmada" {
		t.Errorf("confirmar com a versão atual: %d %v", code, got)
	}
}

func mustAtoi(t *testing.T, s string) int64 {
	t.Helper()
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// Respostas fechadas: nem token de QR, nem autor, nem chave de objeto, nem job.
func TestRespostaDeProvaFechada(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	pid := e.provaDeA(t)
	e.simularWorker(t, pid, "done", resultadoWorkerJSON)

	wantProva := []string{"id", "turma_id", "disciplina_id", "tipo", "titulo", "status", "geracao", "parametros",
		"copiada_de", "ia_modelo", "ia_versao_prompt", "criado_em", "atualizado_em", "confirmada_em", "questoes"}
	wantResumo := []string{"id", "turma_id", "disciplina_id", "tipo", "titulo", "status", "geracao", "copiada_de",
		"total_questoes", "criado_em", "atualizado_em", "confirmada_em"}
	wantQuestao := []string{"tipo", "enunciado", "alternativas", "gabarito", "criterio", "pontos"}
	chaves := func(m map[string]any) []string {
		var out []string
		for k := range m {
			out = append(out, k)
		}
		slices.Sort(out)
		return out
	}
	iguais := func(nome string, m map[string]any, want []string) {
		w := slices.Clone(want)
		slices.Sort(w)
		if got := chaves(m); !slices.Equal(got, w) {
			t.Errorf("%s: chaves %v, want %v", nome, got, w)
		}
	}
	_, got := e.doJSON(t, "GET", "/provas/"+pid, "", c)
	iguais("prova", got, wantProva)
	qs, _ := got["questoes"].([]any)
	for _, q := range qs {
		iguais("questão", q.(map[string]any), wantQuestao)
	}
	_, got = e.doJSON(t, "GET", rotaProvas(e.turma1, e.mat), "", c)
	for _, p := range got["provas"].([]any) {
		iguais("resumo", p.(map[string]any), wantResumo)
	}
	_, got = e.doJSON(t, "POST", "/provas/"+pid+"/copiar", "", c)
	iguais("cópia", got, wantProva)
}

func TestCriarProvaRecusaDadosInvalidos(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	mid := e.materialDeA(t)
	// Material de prof.b (turma 2): mesma recusa que um inexistente.
	midB := func() string {
		code, got := e.upload(t, rotaMateriais(e.turma2, e.mat), "Lista B", "b.pdf", pdfFicticio, e.login(t, "prof.b"))
		if code != 201 {
			t.Fatalf("upload prof.b: %d", code)
		}
		return idDe(t, got)
	}()
	// Material de prof.c (turma 1 + História): mesma turma, outra disciplina.
	e.professorCom(t, "prof.c", e.turma1, e.hist)
	midHist := func() string {
		code, got := e.upload(t, rotaMateriais(e.turma1, e.hist), "Lista H", "h.pdf", pdfFicticio, e.login(t, "prof.c"))
		if code != 201 {
			t.Fatalf("upload prof.c: %d", code)
		}
		return idDe(t, got)
	}()
	path := rotaProvas(e.turma1, e.mat)
	casos := []struct {
		nome, body string
		want       int
		erro       string
	}{
		{"material de outra turma", novaProvaJSON(midB), 400, "dados_invalidos"},
		{"material de outra disciplina", novaProvaJSON(midHist), 400, "dados_invalidos"},
		{"material inexistente", novaProvaJSON("999999"), 400, "dados_invalidos"},
		{"campo desconhecido", strings.Replace(novaProvaJSON(mid), `"tipo": "prova",`, `"tipo": "prova", "turma_id": 2,`, 1), 400, "requisicao_invalida"},
		{"quantidade acima do teto", strings.Replace(novaProvaJSON(mid), `"quantidade": 2`, `"quantidade": 999`, 1), 400, "dados_invalidos"},
		{"não é JSON", "titulo=x", 400, "requisicao_invalida"},
	}
	for _, cs := range casos {
		if code, got := e.doJSON(t, "POST", path, cs.body, c); code != cs.want || got["erro"] != cs.erro {
			t.Errorf("%s: %d %v, want %d %s", cs.nome, code, got, cs.want, cs.erro)
		}
	}
	var n int
	_ = e.db.QueryRow(context.Background(), `SELECT count(*) FROM provas`).Scan(&n)
	if n != 0 {
		t.Errorf("pedidos recusados gravaram %d provas", n)
	}
}

// CSRF: toda rota de escrita de prova exige application/json, inclusive a sem
// corpo (/copiar); um formulário de outro site não confirma nada, nem com um
// corpo JSON válido (versão atual) enviado como text/plain.
func TestEscritaDeProvaExigeJSON(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	pid := e.provaDeA(t)
	e.simularWorker(t, pid, "done", resultadoWorkerJSON)
	mid := e.materialDeA(t)
	n := 0
	for _, r := range rotasDoServidor().rotas() {
		method, pattern, _ := strings.Cut(r.pattern, " ")
		if !strings.Contains(pattern, "/provas") || method == http.MethodGet {
			continue
		}
		n++
		path := strings.NewReplacer("{turma}", id(e.turma1), "{disciplina}", id(e.mat), "{prova}", pid).Replace(pattern)
		body := map[string]string{"POST /turmas/{turma}/disciplinas/{disciplina}/provas": novaProvaJSON(mid),
			"PUT /provas/{prova}": edicaoJSON, "POST /provas/{prova}/confirmar": e.versaoJSON(t, pid, c)}[r.pattern]
		for _, ct := range []string{"text/plain", "application/x-www-form-urlencoded", "multipart/form-data; boundary=x", ""} {
			req := httptest.NewRequest(method, path, strings.NewReader(body))
			if ct != "" {
				req.Header.Set("Content-Type", ct)
			}
			req.AddCookie(c)
			rec := httptest.NewRecorder()
			e.h.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnsupportedMediaType {
				t.Errorf("%s com Content-Type %q: %d, want 415", r.pattern, ct, rec.Code)
			}
		}
	}
	if n != 4 {
		t.Errorf("rotas de escrita de prova = %d, want 4", n)
	}
	var provas, confirmadas int
	_ = e.db.QueryRow(context.Background(),
		`SELECT count(*), count(*) FILTER (WHERE status = 'confirmada') FROM provas`).Scan(&provas, &confirmadas)
	if provas != 1 || confirmadas != 0 {
		t.Errorf("pedidos recusados mudaram o estado: %d provas, %d confirmadas", provas, confirmadas)
	}
}

// O corpo da edição tem teto: acima dele, 400 e nada muda.
func TestEdicaoComCorpoGrandeDemais(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	pid := e.provaDeA(t)
	e.simularWorker(t, pid, "done", resultadoWorkerJSON)
	grande := `{"titulo": "T", "questoes": [{"tipo": "discursiva", "enunciado": "` +
		strings.Repeat("a", 5<<20) + `", "criterio": "c", "pontos": 1}]}`
	if code, got := e.doJSON(t, "PUT", "/provas/"+pid, grande, c); code != 400 || got["erro"] != "requisicao_invalida" {
		t.Errorf("PUT de 5 MiB: %d %v, want 400 requisicao_invalida", code, got)
	}
	_, got := e.doJSON(t, "GET", "/provas/"+pid, "", c)
	if got["titulo"] != "Prova fictícia de frações" {
		t.Errorf("a prova mudou: %v", got["titulo"])
	}
}

// Critério (limite de rascunhos): acima do limite por professor por hora (padrão
// 10), POST da prova responde 429 limite_rascunhos com Retry-After em segundos, e
// nada é gravado. Cópia segue liberada.
func TestLimiteDeRascunhosHTTP(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	mid := e.materialDeA(t)
	var pid string
	for i := range provas.PadraoRascunhosPorHora {
		code, got := e.doJSON(t, "POST", rotaProvas(e.turma1, e.mat), novaProvaJSON(mid), c)
		if code != 201 {
			t.Fatalf("pedido %d: %d %v", i+1, code, got)
		}
		pid = idDe(t, got)
	}
	req := httptest.NewRequest("POST", rotaProvas(e.turma1, e.mat), strings.NewReader(novaProvaJSON(mid)))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	if rec.Code != http.StatusTooManyRequests || !strings.Contains(rec.Body.String(), `"limite_rascunhos"`) {
		t.Fatalf("pedido acima do limite: %d %s", rec.Code, rec.Body)
	}
	if ra, err := strconv.Atoi(rec.Header().Get("Retry-After")); err != nil || ra < 1 || ra > 3600 {
		t.Errorf("Retry-After = %q, want 1..3600", rec.Header().Get("Retry-After"))
	}
	var n int
	_ = e.db.QueryRow(context.Background(), `SELECT count(*) FROM provas`).Scan(&n)
	if n != provas.PadraoRascunhosPorHora {
		t.Errorf("provas gravadas = %d, want %d", n, provas.PadraoRascunhosPorHora)
	}
	e.simularWorker(t, pid, "failed", "")
	if code, got := e.doJSON(t, "POST", "/provas/"+pid+"/copiar", "{}", c); code != 201 {
		t.Errorf("copiar com a cota cheia: %d %v", code, got)
	}

	// A cota é do professor: em outra turma + disciplina dele, também 429.
	ctx := context.Background()
	if _, err := e.db.Exec(ctx, `INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`,
		e.profA, e.turma2, e.hist); err != nil {
		t.Fatal(err)
	}
	var mid2 int64
	if err := e.db.QueryRow(ctx,
		`INSERT INTO materiais (turma_id, disciplina_id, enviado_por, titulo, nome_arquivo, tipo, tamanho, chave_objeto)
		 VALUES ($1, $2, $3, 'Texto fictício', 'texto.pdf', 'application/pdf', 10, 'materiais/hist2') RETURNING id`,
		e.turma2, e.hist, e.profA).Scan(&mid2); err != nil {
		t.Fatal(err)
	}
	if code, got := e.doJSON(t, "POST", rotaProvas(e.turma2, e.hist), novaProvaJSON(id(mid2)), c); code != 429 || got["erro"] != "limite_rascunhos" {
		t.Errorf("outra turma do mesmo professor: %d %v, want 429", code, got)
	}
	// A política vem antes do limite: sem vínculo (ou Administrador), 403, nunca 429.
	if code, got := e.doJSON(t, "POST", rotaProvas(e.turma2, e.mat), novaProvaJSON(mid), c); code != 403 || got["erro"] != "acesso_negado" {
		t.Errorf("turma alheia com a cota cheia: %d %v, want 403", code, got)
	}
	if code, got := e.doJSON(t, "POST", rotaProvas(e.turma1, e.mat), novaProvaJSON(mid), e.login(t, "admin.a")); code != 403 {
		t.Errorf("Administrador: %d %v, want 403", code, got)
	}
}
