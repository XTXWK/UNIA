package httpapi_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The contract lives in docs/spec/openapi.yaml at the repository root. This is a
// light text check so the API module needs no YAML dependency.
func TestOpenAPIDescribesHealth(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	spec := string(raw)
	for _, want := range []string{"openapi: 3.1", "/healthz:", "get:", "'200':", "'503':"} {
		if !strings.Contains(spec, want) {
			t.Errorf("openapi.yaml should contain %q", want)
		}
	}
}

func TestOpenAPIDescribesAuth(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	spec := string(raw)
	for _, want := range []string{
		"/auth/cadastro:", "/auth/confirmar-email:", "/auth/entrar:", "/auth/sair:", "/auth/sessao:",
		"/auth/reenviar-confirmacao:",
		"cookieAuth:", "__Host-sessao", "'429':",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("openapi.yaml should contain %q", want)
		}
	}
}

func TestOpenAPIDescribesAutorizacao(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	spec := string(raw)
	for _, want := range []string{"acesso_negado", "AcessoNegado:", "papel:", "enum: [professor, administrador]"} {
		if !strings.Contains(spec, want) {
			t.Errorf("openapi.yaml should contain %q", want)
		}
	}
}

func TestOpenAPIDescribesProvas(t *testing.T) {
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "docs", "spec", "openapi.yaml"))
	if err != nil {
		t.Fatalf("read openapi.yaml: %v", err)
	}
	spec := string(raw)
	for _, want := range []string{
		"/turmas/{turma}/disciplinas/{disciplina}/provas:", "/provas/{prova}:", "/provas/{prova}/confirmar:",
		"/provas/{prova}/copiar:", "Prova:", "ProvaResumo:", "Questao:", "NovaProva:", "EdicaoProva:",
		"prova_confirmada", "rascunho_em_geracao", "prova_sem_questoes", "enum: [pendente, concluida, falhou, sem_ia]",
	} {
		if !strings.Contains(spec, want) {
			t.Errorf("openapi.yaml should contain %q", want)
		}
	}
}
