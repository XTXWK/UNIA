package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

const (
	maxBytesTeste     = 64 << 10
	validadeLinkTeste = 5 * time.Minute
)

var pdfFicticio = []byte("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n1 0 obj\n<<>>\nendobj\n%%EOF\n")

func rotaMateriais(turma, disciplina int64) string {
	return "/turmas/" + id(turma) + "/disciplinas/" + id(disciplina) + "/materiais"
}

// upload envia um multipart com titulo e arquivo (campos vazios ficam de fora).
func (e *authzEnv) upload(t *testing.T, path, titulo, nome string, conteudo []byte, c *http.Cookie) (int, map[string]any) {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	if titulo != "" {
		_ = mw.WriteField("titulo", titulo)
	}
	if nome != "" {
		fw, err := mw.CreateFormFile("arquivo", nome)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = fw.Write(conteudo)
	}
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.RemoteAddr = "203.0.113.9:40000"
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	var out map[string]any
	_ = json.Unmarshal(rec.Body.Bytes(), &out)
	return rec.Code, out
}

// materialDeA cria, como prof.a, um material na turma 1 + Matemática.
func (e *authzEnv) materialDeA(t *testing.T) string {
	t.Helper()
	code, got := e.upload(t, rotaMateriais(e.turma1, e.mat), "Lista de frações", "fracoes.pdf", pdfFicticio, e.login(t, "prof.a"))
	if code != 201 {
		t.Fatalf("upload de prof.a: %d %v", code, got)
	}
	return idDe(t, got)
}

// professorCom cria um professor fictício vinculado a turma + disciplina.
func (e *authzEnv) professorCom(t *testing.T, nome string, turma, disciplina int64) {
	t.Helper()
	e.professorSemVinculo(t, nome)
	if _, err := e.db.Exec(context.Background(),
		`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) SELECT id, $2, $3 FROM usuarios WHERE usuario = $1`,
		nome, turma, disciplina); err != nil {
		t.Fatalf("vínculo de %s: %v", nome, err)
	}
}

func (e *authzEnv) alunoNaTurma(t *testing.T, turma int64, ident string) string {
	t.Helper()
	var aid int64
	if err := e.db.QueryRow(context.Background(),
		`INSERT INTO alunos (turma_id, nome, identificador) VALUES ($1, 'Aluno Fictício '||$2, $2) RETURNING id`,
		turma, ident).Scan(&aid); err != nil {
		t.Fatal(err)
	}
	return id(aid)
}

// Critério: upload com limite de tamanho e de tipo, guardado no armazenamento.
func TestUploadDeMaterial(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	path := rotaMateriais(e.turma1, e.mat)

	code, got := e.upload(t, path, "Lista de frações", "Frações 1.pdf", pdfFicticio, c)
	if code != 201 {
		t.Fatalf("upload válido: %d %v", code, got)
	}
	if got["titulo"] != "Lista de frações" || got["nome_arquivo"] != "Frações 1.pdf" || got["tipo"] != "application/pdf" ||
		got["tamanho"] != float64(len(pdfFicticio)) {
		t.Errorf("resposta = %v", got)
	}
	objs := e.arm.Objetos()
	if len(objs) != 1 {
		t.Fatalf("objetos = %d, want 1", len(objs))
	}
	for chave, obj := range objs {
		if strings.Contains(chave, "Fra") || !bytes.Equal(obj.Dados, pdfFicticio) {
			t.Errorf("objeto %q = %d bytes", chave, len(obj.Dados))
		}
	}

	grande := append(append([]byte{}, pdfFicticio...), bytes.Repeat([]byte("x"), maxBytesTeste)...)
	recusas := []struct {
		nome     string
		titulo   string
		arquivo  string
		conteudo []byte
		want     int
		erro     string
	}{
		{"grande demais", "Grande", "grande.pdf", grande, 413, "arquivo_grande_demais"},
		{"executável", "Exe", "virus.exe", []byte("MZ\x90\x00\x03"), 415, "tipo_nao_permitido"},
		{"html disfarçado", "Falso", "falso.pdf", []byte("<html><script>x</script>"), 415, "tipo_nao_permitido"},
		{"sem arquivo", "Sem arquivo", "", nil, 400, "requisicao_invalida"},
		{"sem título", "", "aula.pdf", pdfFicticio, 400, "requisicao_invalida"},
	}
	for _, r := range recusas {
		code, got := e.upload(t, path, r.titulo, r.arquivo, r.conteudo, c)
		if code != r.want || got["erro"] != r.erro {
			t.Errorf("%s: %d %v, want %d %s", r.nome, code, got, r.want, r.erro)
		}
	}
	if n := len(e.arm.Objetos()); n != 1 {
		t.Errorf("uploads recusados deixaram objetos: %d", n)
	}

	// Corpo que não é multipart.
	if code, _ := e.do(t, "POST", path, c); code != 400 {
		t.Errorf("corpo JSON no upload: %d, want 400", code)
	}
}

// Critério: listagem, download e entrega respeitam papel e vínculo. Matriz HTTP
// de todas as rotas de material.
func TestHTTPMatrizDeMateriais(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	aluno := e.alunoNaTurma(t, e.turma1, "01")
	// prof.t1: mesma turma, outra disciplina. prof.b: mesma disciplina, outra turma.
	e.professorCom(t, "prof.t1", e.turma1, e.hist)
	cookies := map[string]*http.Cookie{}
	for _, u := range []string{"prof.a", "prof.b", "prof.t1", "admin.a"} {
		cookies[u] = e.login(t, u)
	}
	lista := rotaMateriais(e.turma1, e.mat)
	rotas := []struct{ method, path string }{
		{"GET", lista},
		{"GET", "/materiais/" + mid + "/download"},
		{"GET", "/materiais/" + mid + "/entregas"},
		{"PUT", "/materiais/" + mid + "/entregas/" + aluno},
		{"DELETE", "/materiais/" + mid + "/entregas/" + aluno},
	}
	for _, r := range rotas {
		for quem, want := range map[string]int{"prof.a": 0, "prof.b": 403, "prof.t1": 403, "admin.a": 403} {
			code, erro := e.do(t, r.method, r.path, cookies[quem])
			if want == 0 {
				if code < 200 || code > 299 {
					t.Errorf("%s %s %s = %d (%s), want 2xx", quem, r.method, r.path, code, erro)
				}
				continue
			}
			if code != want || erro != "acesso_negado" {
				t.Errorf("%s %s %s = %d (%s), want 403 acesso_negado", quem, r.method, r.path, code, erro)
			}
		}
		if code, erro := e.do(t, r.method, r.path, nil); code != 401 || erro != "nao_autenticado" {
			t.Errorf("sem sessão %s %s = %d %s", r.method, r.path, code, erro)
		}
	}
	// Upload também: só o vínculo exato.
	for quem, want := range map[string]int{"prof.b": 403, "prof.t1": 403, "admin.a": 403} {
		if code, got := e.upload(t, lista, "X", "x.pdf", pdfFicticio, cookies[quem]); code != want {
			t.Errorf("upload de %s = %d %v, want %d", quem, code, got, want)
		}
	}
	if n := len(e.arm.Objetos()); n != 1 {
		t.Errorf("upload negado chegou ao armazenamento: %d objetos", n)
	}
}

// Critério: link assinado emitido só depois da checagem de permissão; o link expira.
func TestLinkDeDownloadSoDepoisDaChecagem(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	path := "/materiais/" + mid + "/download"
	for _, quem := range []string{"prof.b", "admin.a"} {
		if code, _ := e.do(t, "GET", path, e.login(t, quem)); code != 403 {
			t.Errorf("%s: %d", quem, code)
		}
	}
	_, _ = e.do(t, "GET", path, nil)
	if n := len(e.arm.Links()); n != 0 {
		t.Fatalf("o armazenamento assinou %d link(s) para requisições negadas", n)
	}

	antes := time.Now()
	code, got := e.doJSON(t, "GET", path, "", e.login(t, "prof.a"))
	if code != 200 {
		t.Fatalf("download de prof.a: %d %v", code, got)
	}
	links := e.arm.Links()
	if len(links) != 1 || links[0].Validade != validadeLinkTeste || links[0].NomeArquivo != "fracoes.pdf" {
		t.Fatalf("links = %+v", links)
	}
	url, _ := got["url"].(string)
	expira, err := time.Parse(time.RFC3339, got["expira_em"].(string))
	if url == "" || err != nil || expira.Before(antes.Add(validadeLinkTeste-time.Second)) ||
		expira.After(time.Now().Add(validadeLinkTeste+time.Second)) {
		t.Errorf("resposta = %v (%v)", got, err)
	}
	if !slices.Equal(chavesDe(got), []string{"expira_em", "url"}) {
		t.Errorf("chaves = %v", chavesDe(got))
	}
}

// Critério: arquivo de outro professor não pode ser baixado, nem com id adivinhado.
func TestMaterialDeOutroProfessorNemComIDAdivinhado(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	b := e.login(t, "prof.b")

	codeOutro, corpoOutro := e.doRaw(t, "GET", "/materiais/"+mid+"/download", b)
	codeInex, corpoInex := e.doRaw(t, "GET", "/materiais/999999/download", b)
	if codeOutro != 403 || codeInex != 403 || corpoOutro != corpoInex {
		t.Errorf("de outro: %d %s; inexistente: %d %s (devem ser iguais)", codeOutro, corpoOutro, codeInex, corpoInex)
	}
	for _, malformado := range []string{"abc", "0", "-1", "1e3"} {
		if code, _ := e.do(t, "GET", "/materiais/"+malformado+"/download", b); code != 400 {
			t.Errorf("id %q: %d, want 400", malformado, code)
		}
	}
	// Varredura: nenhum id dá 200 para quem não tem o vínculo.
	for i := int64(1); i <= 20; i++ {
		for _, sufixo := range []string{"/download", "/entregas"} {
			if code, _ := e.do(t, "GET", "/materiais/"+id(i)+sufixo, b); code != 403 {
				t.Errorf("prof.b /materiais/%d%s = %d", i, sufixo, code)
			}
		}
	}
	if n := len(e.arm.Links()); n != 0 {
		t.Errorf("links assinados para prof.b: %d", n)
	}
	// A listagem de prof.b na turma dele não mostra o material de A.
	code, got := e.doJSON(t, "GET", rotaMateriais(e.turma2, e.mat), "", b)
	if code != 200 {
		t.Fatalf("lista de prof.b: %d", code)
	}
	if l, ok := got["materiais"].([]any); !ok || len(l) != 0 {
		t.Errorf("lista de prof.b = %v, want [] (nunca null)", got["materiais"])
	}
}

// Remover o vínculo tira o acesso a listagem, download e entrega na próxima requisição.
func TestRemoverVinculoTiraAcessoAoMaterial(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	c := e.login(t, "prof.a")
	paths := []string{rotaMateriais(e.turma1, e.mat), "/materiais/" + mid + "/download", "/materiais/" + mid + "/entregas"}
	for _, p := range paths {
		if code, _ := e.do(t, "GET", p, c); code != 200 {
			t.Fatalf("antes, %s: %d", p, code)
		}
	}
	if _, err := e.db.Exec(context.Background(), `DELETE FROM vinculos WHERE professor_id = $1`, e.profA); err != nil {
		t.Fatal(err)
	}
	for _, p := range paths {
		if code, _ := e.do(t, "GET", p, c); code != 403 {
			t.Errorf("depois, %s: %d, want 403", p, code)
		}
	}
}

// Acompanhamento de entrega: o professor marca por aluno da turma; aluno de outra turma, 404.
func TestAcompanhamentoDeEntrega(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	a1, a2 := e.alunoNaTurma(t, e.turma1, "01"), e.alunoNaTurma(t, e.turma1, "02")
	deOutra := e.alunoNaTurma(t, e.turma2, "01")
	c := e.login(t, "prof.a")

	for i := 0; i < 2; i++ { // repetir não muda nada
		if code, _ := e.do(t, "PUT", "/materiais/"+mid+"/entregas/"+a1, c); code != 204 {
			t.Fatalf("marcar: %d", code)
		}
	}
	code, got := e.doJSON(t, "GET", "/materiais/"+mid+"/entregas", "", c)
	if code != 200 {
		t.Fatalf("entregas: %d", code)
	}
	alunos, _ := got["alunos"].([]any)
	if len(alunos) != 2 {
		t.Fatalf("alunos = %v", got)
	}
	for _, x := range alunos {
		m := x.(map[string]any)
		entregue := m["entregue_em"] != nil
		if (idDe(t, m) == a1) != entregue {
			t.Errorf("aluno %v: entregue_em = %v", m["id"], m["entregue_em"])
		}
		if idDe(t, m) == a2 && !slices.Contains(chavesDe(m), "entregue_em") {
			t.Error("entregue_em deve vir como null, não sumir")
		}
	}
	code, got = e.doJSON(t, "GET", rotaMateriais(e.turma1, e.mat), "", c)
	lista, _ := got["materiais"].([]any)
	if code != 200 || len(lista) != 1 {
		t.Fatalf("lista: %d %v", code, got)
	}
	if m := lista[0].(map[string]any); m["entregues"] != float64(1) || m["total_alunos"] != float64(2) {
		t.Errorf("contadores = %v", m)
	}

	for _, method := range []string{"PUT", "DELETE"} {
		if code, erro := e.do(t, method, "/materiais/"+mid+"/entregas/"+deOutra, c); code != 404 || erro != "aluno_nao_encontrado" {
			t.Errorf("%s aluno de outra turma: %d %s", method, code, erro)
		}
	}
	if code, _ := e.do(t, "PUT", "/materiais/"+mid+"/entregas/abc", c); code != 400 {
		t.Errorf("aluno malformado: %d", code)
	}
	if code, _ := e.do(t, "DELETE", "/materiais/"+mid+"/entregas/"+a1, c); code != 204 {
		t.Errorf("desmarcar: %d", code)
	}
}

// Respostas fechadas: material nunca traz a chave do objeto nem quem enviou.
func TestRespostasDeMaterialFechadas(t *testing.T) {
	e := newAuthzEnv(t)
	e.materialDeA(t)
	e.alunoNaTurma(t, e.turma1, "01")
	c := e.login(t, "prof.a")
	code, got := e.doJSON(t, "GET", rotaMateriais(e.turma1, e.mat), "", c)
	if code != 200 {
		t.Fatal(code)
	}
	m := got["materiais"].([]any)[0].(map[string]any)
	want := []string{"criado_em", "disciplina_id", "entregues", "id", "nome_arquivo", "tamanho", "tipo", "titulo", "total_alunos", "turma_id"}
	if !slices.Equal(chavesDe(m), want) {
		t.Errorf("chaves do material = %v, want %v", chavesDe(m), want)
	}
	code, got = e.doJSON(t, "GET", "/materiais/"+idDe(t, m)+"/entregas", "", c)
	if code != 200 {
		t.Fatal(code)
	}
	a := got["alunos"].([]any)[0].(map[string]any)
	if !slices.Equal(chavesDe(a), []string{"entregue_em", "id", "identificador", "nome"}) {
		t.Errorf("chaves da entrega = %v", chavesDe(a))
	}
}

// As rotas de material usam o recurso Material na política.
func TestRotasDeMaterialUsamRecursoMaterial(t *testing.T) {
	n := 0
	for _, r := range rotasDoServidor().rotas() {
		if !strings.Contains(r.pattern, "/materiais") {
			continue
		}
		n++
		if p := r.politica; p.publica || !p.exigeRecurso || p.recurso != authz.Material {
			t.Errorf("%s: política = %+v", r.pattern, p)
		}
	}
	if n != 6 {
		t.Errorf("rotas de material = %d, want 6", n)
	}
}

// Contrato: os esquemas de material são fechados e sem chave_objeto nem enviado_por.
func TestContratoDeMaterialFechado(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, nome := range []string{"Material", "LinkDownload", "EntregaAluno"} {
		bloco := esquemaDoContrato(string(raw), nome)
		if bloco == "" {
			t.Errorf("openapi.yaml sem o esquema %s", nome)
			continue
		}
		if !strings.Contains(bloco, "additionalProperties: false") {
			t.Errorf("esquema %s deveria ter additionalProperties: false", nome)
		}
		for _, proibida := range []string{"chave_objeto", "enviado_por"} {
			if strings.Contains(bloco, proibida) {
				t.Errorf("esquema %s expõe %s", nome, proibida)
			}
		}
	}
}

func chavesDe(m map[string]any) []string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	slices.Sort(out)
	return out
}

// doRaw devolve o status e o corpo cru (para comparar respostas byte a byte).
func (e *authzEnv) doRaw(t *testing.T, method, path string, c *http.Cookie) (int, string) {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	req.RemoteAddr = "203.0.113.9:40000"
	if c != nil {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code, rec.Body.String()
}

// uploadCom faz o upload com cabeçalhos extras (Origin, Sec-Fetch-Site).
func (e *authzEnv) uploadCom(t *testing.T, path string, cab map[string]string, c *http.Cookie) int {
	t.Helper()
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	_ = mw.WriteField("titulo", "Lista")
	fw, _ := mw.CreateFormFile("arquivo", "aula.pdf")
	_, _ = fw.Write(pdfFicticio)
	_ = mw.Close()
	req := httptest.NewRequest(http.MethodPost, path, &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	for k, v := range cab {
		req.Header.Set(k, v)
	}
	req.RemoteAddr = "203.0.113.9:40000"
	req.AddCookie(c)
	rec := httptest.NewRecorder()
	e.h.ServeHTTP(rec, req)
	return rec.Code
}

// Revisão de segurança: multipart é um tipo "simples" de CORS, então o upload não
// tem a proteção do "só JSON". Origem de outro site é recusada antes de gravar.
func TestUploadDeOutraOrigemRecusado(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	path := rotaMateriais(e.turma1, e.mat)
	recusas := []map[string]string{
		{"Origin": "https://evil.example"},
		{"Origin": "http://localhost:3000.evil.example"},
		{"Origin": "null"},
		{"Sec-Fetch-Site": "cross-site"},
		{"Origin": "https://evil.example", "Sec-Fetch-Site": "same-site"},
	}
	for _, cab := range recusas {
		if code := e.uploadCom(t, path, cab, c); code != 403 {
			t.Errorf("%v: %d, want 403", cab, code)
		}
	}
	if n := len(e.arm.Objetos()); n != 0 {
		t.Fatalf("upload de outra origem chegou ao armazenamento: %d", n)
	}
	// O front (WEB_BASE_URL) e quem chama sem navegador (sem Origin) passam.
	for _, cab := range []map[string]string{
		{"Origin": "http://localhost:3000", "Sec-Fetch-Site": "same-site"},
		{},
	} {
		if code := e.uploadCom(t, path, cab, c); code != 201 {
			t.Errorf("%v: %d, want 201", cab, code)
		}
	}
}

// Limite exato: MaxBytes passa, MaxBytes+1 não.
func TestUploadNoLimiteExato(t *testing.T) {
	e := newAuthzEnv(t)
	c := e.login(t, "prof.a")
	path := rotaMateriais(e.turma1, e.mat)
	cheio := append(append([]byte{}, pdfFicticio...), bytes.Repeat([]byte("x"), maxBytesTeste-len(pdfFicticio))...)
	if code, got := e.upload(t, path, "Cheio", "cheio.pdf", cheio, c); code != 201 {
		t.Errorf("exatamente MaxBytes: %d %v", code, got)
	}
	if code, got := e.upload(t, path, "Passou", "passou.pdf", append(cheio, 'x'), c); code != 413 {
		t.Errorf("MaxBytes+1: %d %v", code, got)
	}
}

// O link assinado e a credencial S3 nunca vão para o log.
func TestLogsDeMaterialSemLink(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	c := e.login(t, "prof.a")
	e.logs.Reset()
	code, got := e.doJSON(t, "GET", "/materiais/"+mid+"/download", "", c)
	if code != 200 {
		t.Fatal(code)
	}
	_, _ = e.upload(t, rotaMateriais(e.turma1, e.mat), "X", "x.exe", []byte("MZ"), c)
	logs := e.logs.String()
	for _, proibido := range []string{got["url"].(string), "armazenamento.invalid", "X-Amz-", "validade="} {
		if strings.Contains(logs, proibido) {
			t.Errorf("log contém %q", proibido)
		}
	}
}

// Entrega cruzada: prof.b não marca entrega em material de A, nem com aluno da turma dele.
func TestEntregaCruzadaNegada(t *testing.T) {
	e := newAuthzEnv(t)
	mid := e.materialDeA(t)
	alunoDeB := e.alunoNaTurma(t, e.turma2, "01")
	b := e.login(t, "prof.b")
	for _, method := range []string{"PUT", "DELETE"} {
		if code, erro := e.do(t, method, "/materiais/"+mid+"/entregas/"+alunoDeB, b); code != 403 || erro != "acesso_negado" {
			t.Errorf("%s: %d %s", method, code, erro)
		}
	}
	var n int
	if err := e.db.QueryRow(context.Background(), `SELECT count(*) FROM material_entregas`).Scan(&n); err != nil || n != 0 {
		t.Errorf("entregas = %d, %v", n, err)
	}
}
