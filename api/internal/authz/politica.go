// Package authz is the central authorization policy: who (role and teaching
// links) may do what on which resource. Every route goes through it; anything
// the rule table does not grant is denied.
package authz

import "errors"

// ErrNegado is returned for every denied request.
var ErrNegado = errors.New("authz: acesso negado")

// Papel is a user role. The zero value is unknown and is always denied.
type Papel int

// Roles.
const (
	Professor Papel = iota + 1
	Administrador
)

var nomesPapel = map[Papel]string{Professor: "professor", Administrador: "administrador"}

// Papeis lists every known role.
func Papeis() []Papel { return []Papel{Professor, Administrador} }

func (p Papel) String() string {
	if n, ok := nomesPapel[p]; ok {
		return n
	}
	return "desconhecido"
}

// ParsePapel maps the stored name to a role; anything else gives the zero value.
func ParsePapel(s string) Papel {
	for p, n := range nomesPapel {
		if n == s {
			return p
		}
	}
	return 0
}

// Acao is what the request does with the resource.
type Acao int

// Actions.
const (
	Ler Acao = iota + 1
	Escrever
)

// Acoes lists every known action.
func Acoes() []Acao { return []Acao{Ler, Escrever} }

func (a Acao) String() string {
	switch a {
	case Ler:
		return "ler"
	case Escrever:
		return "escrever"
	}
	return "desconhecida"
}

// Recurso is a kind of data protected by the policy.
type Recurso int

// Resources. New tasks add their resource here, a rule in regras and a line in
// the matrix test.
const (
	// Cadastro: turmas, disciplinas, alunos, vínculos e convites (gestão do Administrador).
	Cadastro Recurso = iota + 1
	// Turma: dados de uma turma (alunos).
	Turma
	// Disciplina: dados de uma disciplina.
	Disciplina
	// Material: materiais de aula de uma turma + disciplina.
	Material
	// Prova: conteúdo de prova, gabarito, leituras e notas de uma turma + disciplina.
	Prova
	// MinhasTurmas: as turmas, disciplinas e alunos dos vínculos do próprio
	// professor (GET /eu/turmas). Não tem alvo: a consulta filtra pelo usuário da
	// sessão, então a regra concede pelo papel e o professor sem vínculo recebe
	// lista vazia.
	MinhasTurmas
	// InicioProfessor: resumo da tela inicial do professor, só com os dados dele.
	InicioProfessor
	// InicioAdministrador: resumo da tela inicial do Administrador (contagens de cadastro).
	InicioAdministrador
)

// Recursos lists every known resource.
func Recursos() []Recurso {
	return []Recurso{
		Cadastro, Turma, Disciplina, Material, Prova, MinhasTurmas, InicioProfessor, InicioAdministrador,
	}
}

func (r Recurso) String() string {
	switch r {
	case Cadastro:
		return "cadastro"
	case Turma:
		return "turma"
	case Disciplina:
		return "disciplina"
	case Material:
		return "material"
	case Prova:
		return "prova"
	case MinhasTurmas:
		return "minhas_turmas"
	case InicioProfessor:
		return "inicio_professor"
	case InicioAdministrador:
		return "inicio_administrador"
	}
	return "desconhecido"
}

// ConteudoDeProva reports whether the resource carries exam content, which the
// Administrator never reaches (regra 2 do CLAUDE.md).
func (r Recurso) ConteudoDeProva() bool { return r == Prova }

// VedadoAoAdministrador reports the resources the Administrator never reaches,
// whatever the rule table says: exam content (regra 2) and class materials
// (premissa "Administrador e materiais").
func (r Recurso) VedadoAoAdministrador() bool { return r.ConteudoDeProva() || r == Material }

// Vinculo says the professor teaches DisciplinaID in TurmaID.
type Vinculo struct {
	TurmaID      int64
	DisciplinaID int64
}

// Sujeito is who makes the request, loaded from the database on every request.
type Sujeito struct {
	UsuarioID int64
	Papel     Papel
	Vinculos  []Vinculo
}

// Alvo is the class and subject the request touches. Zero fields mean unknown.
type Alvo struct {
	TurmaID      int64
	DisciplinaID int64
}

// escopo is how a rule uses the teaching links.
type escopo int

const (
	livre              escopo = iota + 1 // the role alone grants access
	porTurma                             // a link to the target class, any subject
	porDisciplina                        // a link to the target subject, any class
	porTurmaDisciplina                   // a link to exactly the target class + subject
)

type chave struct {
	papel   Papel
	recurso Recurso
	acao    Acao
}

// regras is the whole policy. A missing key is a denial.
var regras = map[chave]escopo{
	{Professor, Turma, Ler}:         porTurma,
	{Professor, Disciplina, Ler}:    porDisciplina,
	{Professor, Material, Ler}:      porTurmaDisciplina,
	{Professor, Material, Escrever}: porTurmaDisciplina,
	{Professor, Prova, Ler}:         porTurmaDisciplina,
	{Professor, Prova, Escrever}:    porTurmaDisciplina,
	// The handlers read only the caller's own data (Sujeito.UsuarioID).
	{Professor, MinhasTurmas, Ler}:            livre,
	{Professor, InicioProfessor, Ler}:         livre,
	{Administrador, InicioAdministrador, Ler}: livre,
	{Administrador, Cadastro, Ler}:            livre,
	{Administrador, Cadastro, Escrever}:       livre,
	{Administrador, Turma, Ler}:               livre,
	{Administrador, Disciplina, Ler}:          livre,
}

// Autorizar returns nil only if a rule grants acao on recurso at alvo to s.
func Autorizar(s Sujeito, acao Acao, recurso Recurso, alvo Alvo) error {
	if s.UsuarioID <= 0 {
		return ErrNegado
	}
	// Hard stop, independent of the table: the Administrator never reaches exam
	// content nor class materials.
	if s.Papel == Administrador && recurso.VedadoAoAdministrador() {
		return ErrNegado
	}
	esc, ok := regras[chave{s.Papel, recurso, acao}]
	if !ok {
		return ErrNegado
	}
	if esc == livre {
		return nil
	}
	// Only professors get rules that depend on links; the database gives links
	// to professors only, and this check keeps it so even for a forged Sujeito.
	if s.Papel != Professor {
		return ErrNegado
	}
	for _, v := range s.Vinculos {
		if cobre(esc, v, alvo) {
			return nil
		}
	}
	return ErrNegado
}

func cobre(esc escopo, v Vinculo, a Alvo) bool {
	turma := a.TurmaID > 0 && v.TurmaID == a.TurmaID
	disciplina := a.DisciplinaID > 0 && v.DisciplinaID == a.DisciplinaID
	switch esc {
	case porTurma:
		return turma
	case porDisciplina:
		return disciplina
	case porTurmaDisciplina:
		return turma && disciplina
	}
	return false
}
