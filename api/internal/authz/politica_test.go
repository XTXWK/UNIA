package authz_test

import (
	"errors"
	"fmt"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
)

// IDs fictícios. O alvo de toda checagem é a turma 1 + disciplina 1.
const (
	turma1, turma2           int64 = 1, 2
	disciplina1, disciplina2 int64 = 1, 2
)

var alvo = authz.Alvo{TurmaID: turma1, DisciplinaID: disciplina1}

// Situações de vínculo do sujeito em relação ao alvo.
type situacao int

const (
	semVinculo situacao = iota
	vinculoExato
	outraTurma      // mesma disciplina, outra turma
	outraDisciplina // mesma turma, outra disciplina
	nSituacoes
)

func (s situacao) String() string {
	return [...]string{"sem vínculo", "vínculo exato", "outra turma", "outra disciplina"}[s]
}

func (s situacao) vinculos() []authz.Vinculo {
	switch s {
	case vinculoExato:
		return []authz.Vinculo{{TurmaID: turma1, DisciplinaID: disciplina1}}
	case outraTurma:
		return []authz.Vinculo{{TurmaID: turma2, DisciplinaID: disciplina1}}
	case outraDisciplina:
		return []authz.Vinculo{{TurmaID: turma1, DisciplinaID: disciplina2}}
	}
	return nil
}

type chave struct {
	papel   authz.Papel
	recurso authz.Recurso
	acao    authz.Acao
}

// p = permitido, n = negado, na ordem: sem vínculo, vínculo exato, outra turma, outra disciplina.
const p, n = true, false

// matriz é a especificação da política: cada papel x cada recurso x cada ação.
// TestMatrizCompleta falha se aparecer combinação sem linha aqui.
var matriz = map[chave][nSituacoes]bool{
	{authz.Professor, authz.Cadastro, authz.Ler}:        {n, n, n, n},
	{authz.Professor, authz.Cadastro, authz.Escrever}:   {n, n, n, n},
	{authz.Professor, authz.Turma, authz.Ler}:           {n, p, n, p},
	{authz.Professor, authz.Turma, authz.Escrever}:      {n, n, n, n},
	{authz.Professor, authz.Disciplina, authz.Ler}:      {n, p, p, n},
	{authz.Professor, authz.Disciplina, authz.Escrever}: {n, n, n, n},
	{authz.Professor, authz.Material, authz.Ler}:        {n, p, n, n},
	{authz.Professor, authz.Material, authz.Escrever}:   {n, p, n, n},
	{authz.Professor, authz.Prova, authz.Ler}:           {n, p, n, n},
	{authz.Professor, authz.Prova, authz.Escrever}:      {n, p, n, n},
	// MinhasTurmas: o professor lê os próprios vínculos (a consulta filtra pelo
	// usuário da sessão); sem vínculo, a lista vem vazia, não negada.
	{authz.Professor, authz.MinhasTurmas, authz.Ler}:      {p, p, p, p},
	{authz.Professor, authz.MinhasTurmas, authz.Escrever}: {n, n, n, n},
	// A4: cada papel lê só o resumo da própria tela inicial (dados do próprio sujeito).
	{authz.Professor, authz.InicioProfessor, authz.Ler}:          {p, p, p, p},
	{authz.Professor, authz.InicioProfessor, authz.Escrever}:     {n, n, n, n},
	{authz.Professor, authz.InicioAdministrador, authz.Ler}:      {n, n, n, n},
	{authz.Professor, authz.InicioAdministrador, authz.Escrever}: {n, n, n, n},

	// O Administrador não tem vínculos no banco; mesmo forjados no Sujeito, não mudam nada.
	{authz.Administrador, authz.Cadastro, authz.Ler}:                 {p, p, p, p},
	{authz.Administrador, authz.Cadastro, authz.Escrever}:            {p, p, p, p},
	{authz.Administrador, authz.Turma, authz.Ler}:                    {p, p, p, p},
	{authz.Administrador, authz.Turma, authz.Escrever}:               {n, n, n, n},
	{authz.Administrador, authz.Disciplina, authz.Ler}:               {p, p, p, p},
	{authz.Administrador, authz.Disciplina, authz.Escrever}:          {n, n, n, n},
	{authz.Administrador, authz.Material, authz.Ler}:                 {n, n, n, n},
	{authz.Administrador, authz.Material, authz.Escrever}:            {n, n, n, n},
	{authz.Administrador, authz.Prova, authz.Ler}:                    {n, n, n, n},
	{authz.Administrador, authz.Prova, authz.Escrever}:               {n, n, n, n},
	{authz.Administrador, authz.InicioProfessor, authz.Ler}:          {n, n, n, n},
	{authz.Administrador, authz.InicioProfessor, authz.Escrever}:     {n, n, n, n},
	{authz.Administrador, authz.InicioAdministrador, authz.Ler}:      {p, p, p, p},
	{authz.Administrador, authz.InicioAdministrador, authz.Escrever}: {n, n, n, n},
	// O Administrador não tem vínculos: "minhas turmas" não existe para ele (403).
	{authz.Administrador, authz.MinhasTurmas, authz.Ler}:      {n, n, n, n},
	{authz.Administrador, authz.MinhasTurmas, authz.Escrever}: {n, n, n, n},
}

func TestMatrizCompleta(t *testing.T) {
	total := 0
	for _, papel := range authz.Papeis() {
		for _, recurso := range authz.Recursos() {
			for _, acao := range authz.Acoes() {
				total++
				if _, ok := matriz[chave{papel, recurso, acao}]; !ok {
					t.Errorf("matriz sem linha para %v x %v x %v: acrescente a regra e o teste", papel, recurso, acao)
				}
			}
		}
	}
	if total != len(matriz) {
		t.Errorf("matriz tem %d linhas, mas há %d combinações", len(matriz), total)
	}
}

func TestMatrizPapelRecurso(t *testing.T) {
	for k, esperado := range matriz {
		for s := situacao(0); s < nSituacoes; s++ {
			t.Run(fmt.Sprintf("%v/%v/%v/%v", k.papel, k.recurso, k.acao, s), func(t *testing.T) {
				sujeito := authz.Sujeito{UsuarioID: 10, Papel: k.papel, Vinculos: s.vinculos()}
				err := authz.Autorizar(sujeito, k.acao, k.recurso, alvo)
				switch {
				case esperado[s] && err != nil:
					t.Errorf("deveria permitir, veio %v", err)
				case !esperado[s] && !errors.Is(err, authz.ErrNegado):
					t.Errorf("deveria negar com ErrNegado, veio %v", err)
				}
			})
		}
	}
}

func TestAdministradorNuncaAlcancaConteudoDeProva(t *testing.T) {
	// Vínculos forjados, alvo zerado ou com IDs quaisquer: nada abre conteúdo de prova.
	forjados := []authz.Vinculo{
		{TurmaID: turma1, DisciplinaID: disciplina1},
		{TurmaID: turma2, DisciplinaID: disciplina2},
	}
	alvos := []authz.Alvo{{}, alvo, {TurmaID: turma2, DisciplinaID: disciplina2}}
	achou := false
	for _, recurso := range authz.Recursos() {
		if !recurso.ConteudoDeProva() {
			continue
		}
		achou = true
		for _, acao := range authz.Acoes() {
			for _, a := range alvos {
				for _, v := range [][]authz.Vinculo{nil, forjados} {
					s := authz.Sujeito{UsuarioID: 1, Papel: authz.Administrador, Vinculos: v}
					if err := authz.Autorizar(s, acao, recurso, a); !errors.Is(err, authz.ErrNegado) {
						t.Errorf("Administrador alcançou %v/%v (alvo %+v, vínculos %v): err=%v", recurso, acao, a, v, err)
					}
				}
			}
		}
	}
	if !achou {
		t.Fatal("nenhum recurso marcado como conteúdo de prova; Prova deveria estar")
	}
	if !authz.Prova.ConteudoDeProva() {
		t.Error("Prova deve ser marcada como conteúdo de prova")
	}
}

func TestNegaPorPadrao(t *testing.T) {
	prof := authz.Sujeito{UsuarioID: 10, Papel: authz.Professor, Vinculos: vinculoExato.vinculos()}
	casos := []struct {
		nome    string
		s       authz.Sujeito
		acao    authz.Acao
		recurso authz.Recurso
		alvo    authz.Alvo
	}{
		{"sujeito vazio", authz.Sujeito{}, authz.Ler, authz.Turma, alvo},
		{"sem usuário", authz.Sujeito{Papel: authz.Administrador}, authz.Ler, authz.Cadastro, alvo},
		{"papel desconhecido", authz.Sujeito{UsuarioID: 10, Papel: authz.Papel(0), Vinculos: prof.Vinculos}, authz.Ler, authz.Turma, alvo},
		{"papel fora do enum", authz.Sujeito{UsuarioID: 10, Papel: authz.Papel(99)}, authz.Ler, authz.Cadastro, alvo},
		{"recurso zero", prof, authz.Ler, authz.Recurso(0), alvo},
		{"recurso fora do enum", prof, authz.Ler, authz.Recurso(99), alvo},
		{"ação zero", prof, authz.Acao(0), authz.Prova, alvo},
		{"ação fora do enum", prof, authz.Acao(99), authz.Prova, alvo},
		{"alvo zerado com vínculo exigido", prof, authz.Ler, authz.Prova, authz.Alvo{}},
		{"alvo sem disciplina", prof, authz.Ler, authz.Prova, authz.Alvo{TurmaID: turma1}},
		{"vínculo zerado contra alvo zerado", authz.Sujeito{UsuarioID: 10, Papel: authz.Professor, Vinculos: []authz.Vinculo{{}}}, authz.Ler, authz.Turma, authz.Alvo{}},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			if err := authz.Autorizar(c.s, c.acao, c.recurso, c.alvo); !errors.Is(err, authz.ErrNegado) {
				t.Errorf("deveria negar, veio %v", err)
			}
		})
	}
}

func TestParsePapel(t *testing.T) {
	for in, want := range map[string]authz.Papel{
		"professor": authz.Professor, "administrador": authz.Administrador,
		"": authz.Papel(0), "Administrador": authz.Papel(0), "admin": authz.Papel(0),
	} {
		if got := authz.ParsePapel(in); got != want {
			t.Errorf("ParsePapel(%q) = %v, want %v", in, got, want)
		}
	}
	for _, papel := range authz.Papeis() {
		if authz.ParsePapel(papel.String()) != papel {
			t.Errorf("String/ParsePapel não fazem ida e volta para %v", papel)
		}
	}
}

// Revisão de segurança da A5: o Administrador nunca chega a material, nem com uma
// regra adicionada por engano na tabela (trava fixa, como a de Prova).
func TestAdministradorNuncaChegaAMaterial(t *testing.T) {
	if !authz.Material.VedadoAoAdministrador() || !authz.Prova.VedadoAoAdministrador() {
		t.Error("Material e Prova devem ser vedados ao Administrador")
	}
	for _, r := range []authz.Recurso{authz.Cadastro, authz.Turma, authz.Disciplina, authz.InicioAdministrador} {
		if r.VedadoAoAdministrador() {
			t.Errorf("%s não deveria ser vedado ao Administrador", r)
		}
	}
}
