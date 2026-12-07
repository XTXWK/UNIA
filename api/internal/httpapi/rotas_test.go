package httpapi

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

func discardLogger() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

// rotasDoServidor monta o roteador real. Serviços nil bastam: os testes daqui
// não chegam aos handlers, só à política (que nega antes de usar o serviço).
func rotasDoServidor() *router {
	return newRouter(discardLogger(), nil, Servicos{})
}

func TestTodaRotaTemPolitica(t *testing.T) {
	rotas := rotasDoServidor().rotas()
	if len(rotas) == 0 {
		t.Fatal("nenhuma rota registrada")
	}
	for _, r := range rotas {
		if r.politica == nil {
			t.Errorf("rota %q sem política", r.pattern)
		}
	}
}

func TestRotaSemPoliticaFalha(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("registrar rota sem política deveria entrar em pânico na subida")
		}
	}()
	r := newRouter(discardLogger(), nil, Servicos{})
	r.handle("GET /sem-politica", nil, http.NotFoundHandler())
}

func TestPoliticaExigeAlvo(t *testing.T) {
	defer func() {
		if recover() == nil {
			t.Error("exige sem extrator de alvo deveria entrar em pânico")
		}
	}()
	exige(authz.Ler, authz.Prova, extrator{})
}

// Um id no caminho que o extrator não confere passaria pela política sem checagem
// (IDOR): a rota é recusada na subida.
func TestRotaComParametroNaoConferidoFalha(t *testing.T) {
	casos := []struct {
		pattern string
		p       *politica
	}{
		{"GET /turmas/{turma}/disciplinas/{disciplina}/provas/{prova}", exige(authz.Ler, authz.Prova, alvoDoCaminho)},
		{"GET /provas/{prova}", exige(authz.Ler, authz.Prova, semAlvo)},
		{"GET /turmas/{turma}", autenticado()},
		{"GET /turmas/{turma}", publica()},
		{"GET /arquivos/{caminho...}", exige(authz.Ler, authz.Material, alvoDoCaminho)},
	}
	for _, c := range casos {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s deveria ser recusada", c.pattern)
				}
			}()
			newRouter(discardLogger(), nil, Servicos{}).handle(c.pattern, c.p, http.NotFoundHandler())
		}()
	}
	// Com todos os parâmetros conferidos, registra.
	newRouter(discardLogger(), nil, Servicos{}).handle("GET /turmas/{turma}/disciplinas/{disciplina}",
		exige(authz.Ler, authz.Material, alvoDoCaminho), http.NotFoundHandler())
}

var (
	openapiPathRe   = regexp.MustCompile(`^  (/\S*):\s*$`)
	openapiMethodRe = regexp.MustCompile(`^    (get|post|put|patch|delete):\s*$`)
)

// rotasDoContrato lê "MÉTODO /caminho" de docs/spec/openapi.yaml (leitura de texto,
// sem dependência de YAML).
func rotasDoContrato(t *testing.T) []string {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	var out []string
	path, inPaths := "", false
	for line := range strings.SplitSeq(string(raw), "\n") {
		line = strings.TrimRight(line, "\r")
		switch {
		case line == "paths:":
			inPaths = true
		case inPaths && line != "" && !strings.HasPrefix(line, " "):
			inPaths = false
		case inPaths && openapiPathRe.MatchString(line):
			path = openapiPathRe.FindStringSubmatch(line)[1]
		case inPaths && path != "" && openapiMethodRe.MatchString(line):
			out = append(out, strings.ToUpper(openapiMethodRe.FindStringSubmatch(line)[1])+" "+path)
		}
	}
	slices.Sort(out)
	return out
}

func TestRotasIguaisAoContrato(t *testing.T) {
	var servidor []string
	for _, r := range rotasDoServidor().rotas() {
		servidor = append(servidor, r.pattern)
	}
	slices.Sort(servidor)
	contrato := rotasDoContrato(t)
	for _, r := range servidor {
		if !slices.Contains(contrato, r) {
			t.Errorf("rota %q não está no openapi.yaml", r)
		}
	}
	for _, r := range contrato {
		if !slices.Contains(servidor, r) {
			t.Errorf("openapi.yaml descreve %q, mas o servidor não registra", r)
		}
	}
}

// Nega por padrão no HTTP: sem sessão, nenhuma rota não pública chega ao handler.
func TestRotasNaoPublicasExigemSessao(t *testing.T) {
	r := rotasDoServidor()
	h := wrapMiddleware(discardLogger(), r)
	checadas := 0
	for _, rota := range r.rotas() {
		if rota.politica.publica {
			continue
		}
		checadas++
		method, path, _ := strings.Cut(rota.pattern, " ")
		path = pathParamRe.ReplaceAllString(path, "1")
		req := httptest.NewRequest(method, path, strings.NewReader("{}"))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var body struct {
			Erro string `json:"erro"`
		}
		_ = json.Unmarshal(rec.Body.Bytes(), &body)
		if rec.Code != http.StatusUnauthorized || body.Erro != "nao_autenticado" {
			t.Errorf("%s sem sessão: %d %q, want 401 nao_autenticado", rota.pattern, rec.Code, body.Erro)
		}
	}
	if checadas == 0 {
		t.Fatal("nenhuma rota protegida; /auth/sessao deveria estar")
	}
}

// As rotas públicas são uma lista fechada: virar pública exige mudar este teste.
func TestRotasPublicasConhecidas(t *testing.T) {
	permitidas := []string{
		"GET /healthz", "POST /auth/cadastro", "POST /auth/confirmar-email", "POST /auth/entrar", "POST /auth/sair",
		"POST /auth/reenviar-confirmacao",
	}
	for _, r := range rotasDoServidor().rotas() {
		if r.politica.publica && !slices.Contains(permitidas, r.pattern) {
			t.Errorf("rota pública inesperada: %q", r.pattern)
		}
	}
}
