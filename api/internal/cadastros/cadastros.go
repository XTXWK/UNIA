// Package cadastros holds the Administrator's registry: classes (turmas),
// subjects (disciplinas), students (alunos) and teaching links (vínculos). It
// knows nothing about HTTP or authorization; httpapi checks the policy first.
//
// Nothing here carries exam content: these types are returned to the
// Administrator and to professors linked by class or subject only.
package cadastros

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Errors returned to callers. Their messages are safe to show to a client.
var (
	ErrDadosInvalidos     = errors.New("cadastros: dados inválidos")
	ErrNaoEncontrado      = errors.New("cadastros: não encontrado")
	ErrVinculoExistente   = errors.New("cadastros: esta turma + disciplina já tem professor")
	ErrAlunoExistente     = errors.New("cadastros: identificador já usado na turma")
	ErrReferenciaInvalida = errors.New("cadastros: professor, turma ou disciplina inexistente")
	ErrEmUso              = errors.New("cadastros: em uso por vínculos ou alunos")
)

const (
	maxNome          = 120
	maxIdentificador = 32
)

// Turma is a group of students.
type Turma struct {
	ID   int64
	Nome string
}

// Disciplina is a subject.
type Disciplina struct {
	ID   int64
	Nome string
}

// Aluno is a student of one class.
type Aluno struct {
	ID            int64
	TurmaID       int64
	Nome          string
	Identificador string
}

// Professor is a user with the professor role.
type Professor struct {
	ID      int64
	Usuario string
}

// Vinculo says Professor teaches Disciplina in Turma.
type Vinculo struct {
	ID         int64
	Professor  Professor
	Turma      Turma
	Disciplina Disciplina
}

// ValidarNome trims s and requires 1 to 120 characters without control characters.
func ValidarNome(s string) (string, error) { return validarTexto(s, maxNome) }

// ValidarIdentificador trims s and requires 1 to 32 characters without control characters.
func ValidarIdentificador(s string) (string, error) { return validarTexto(s, maxIdentificador) }

func validarTexto(s string, limite int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > limite {
		return "", ErrDadosInvalidos
	}
	// Controle (Cc) e formato invisível (Cf: bidi, espaço de largura zero, BOM),
	// que fariam dois nomes parecerem iguais na lista, no PDF e na correção.
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return "", ErrDadosInvalidos
	}
	return s, nil
}

// Store reads and writes the registry in Postgres.
type Store struct {
	db *pgxpool.Pool
}

// NewStore returns a Store over db.
func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

func pgCode(err error) (code, constraint string) {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code, pgErr.ConstraintName
	}
	return "", ""
}

func naoEncontrado(err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNaoEncontrado
	}
	return err
}

// ---- Turmas -----------------------------------------------------------------

// ListarTurmas returns every class, by name.
func (s *Store) ListarTurmas(ctx context.Context) ([]Turma, error) {
	return listarNomeados[Turma](ctx, s.db, `SELECT id, nome FROM turmas ORDER BY nome, id`,
		func(t *Turma) []any { return []any{&t.ID, &t.Nome} })
}

// CriarTurma creates a class.
func (s *Store) CriarTurma(ctx context.Context, nome string) (Turma, error) {
	nome, err := ValidarNome(nome)
	if err != nil {
		return Turma{}, err
	}
	t := Turma{Nome: nome}
	if err := s.db.QueryRow(ctx, `INSERT INTO turmas (nome) VALUES ($1) RETURNING id`, nome).Scan(&t.ID); err != nil {
		return Turma{}, fmt.Errorf("cadastros: create class: %w", err)
	}
	return t, nil
}

// ObterTurma returns one class.
func (s *Store) ObterTurma(ctx context.Context, id int64) (Turma, error) {
	t := Turma{ID: id}
	err := s.db.QueryRow(ctx, `SELECT nome FROM turmas WHERE id = $1`, id).Scan(&t.Nome)
	if err != nil {
		return Turma{}, naoEncontrado(err)
	}
	return t, nil
}

// RenomearTurma changes the name of a class.
func (s *Store) RenomearTurma(ctx context.Context, id int64, nome string) (Turma, error) {
	nome, err := ValidarNome(nome)
	if err != nil {
		return Turma{}, err
	}
	tag, err := s.db.Exec(ctx, `UPDATE turmas SET nome = $2 WHERE id = $1`, id, nome)
	if err != nil {
		return Turma{}, fmt.Errorf("cadastros: rename class: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Turma{}, ErrNaoEncontrado
	}
	return Turma{ID: id, Nome: nome}, nil
}

// RemoverTurma deletes a class with no links and no students; otherwise ErrEmUso.
func (s *Store) RemoverTurma(ctx context.Context, id int64) error {
	return s.removerSeLivre(ctx, "turmas", id,
		`SELECT EXISTS (SELECT 1 FROM vinculos WHERE turma_id = $1)
		     OR EXISTS (SELECT 1 FROM alunos WHERE turma_id = $1)`)
}

// ---- Disciplinas ------------------------------------------------------------

// ListarDisciplinas returns every subject, by name.
func (s *Store) ListarDisciplinas(ctx context.Context) ([]Disciplina, error) {
	return listarNomeados[Disciplina](ctx, s.db, `SELECT id, nome FROM disciplinas ORDER BY nome, id`,
		func(d *Disciplina) []any { return []any{&d.ID, &d.Nome} })
}

// CriarDisciplina creates a subject.
func (s *Store) CriarDisciplina(ctx context.Context, nome string) (Disciplina, error) {
	nome, err := ValidarNome(nome)
	if err != nil {
		return Disciplina{}, err
	}
	d := Disciplina{Nome: nome}
	if err := s.db.QueryRow(ctx, `INSERT INTO disciplinas (nome) VALUES ($1) RETURNING id`, nome).Scan(&d.ID); err != nil {
		return Disciplina{}, fmt.Errorf("cadastros: create subject: %w", err)
	}
	return d, nil
}

// ObterDisciplina returns one subject.
func (s *Store) ObterDisciplina(ctx context.Context, id int64) (Disciplina, error) {
	d := Disciplina{ID: id}
	err := s.db.QueryRow(ctx, `SELECT nome FROM disciplinas WHERE id = $1`, id).Scan(&d.Nome)
	if err != nil {
		return Disciplina{}, naoEncontrado(err)
	}
	return d, nil
}

// RenomearDisciplina changes the name of a subject.
func (s *Store) RenomearDisciplina(ctx context.Context, id int64, nome string) (Disciplina, error) {
	nome, err := ValidarNome(nome)
	if err != nil {
		return Disciplina{}, err
	}
	tag, err := s.db.Exec(ctx, `UPDATE disciplinas SET nome = $2 WHERE id = $1`, id, nome)
	if err != nil {
		return Disciplina{}, fmt.Errorf("cadastros: rename subject: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return Disciplina{}, ErrNaoEncontrado
	}
	return Disciplina{ID: id, Nome: nome}, nil
}

// RemoverDisciplina deletes a subject with no links; otherwise ErrEmUso.
func (s *Store) RemoverDisciplina(ctx context.Context, id int64) error {
	return s.removerSeLivre(ctx, "disciplinas", id,
		`SELECT EXISTS (SELECT 1 FROM vinculos WHERE disciplina_id = $1)`)
}

// removerSeLivre locks the row (FOR UPDATE conflicts with the KEY SHARE lock a
// concurrent insert of a link or student takes), checks emUso and deletes. The
// foreign keys are ON DELETE RESTRICT (0004, 0005), so the database refuses too.
// tabela comes only from the constants of this file.
func (s *Store) removerSeLivre(ctx context.Context, tabela string, id int64, emUso string) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var x int64
		if err := tx.QueryRow(ctx, `SELECT id FROM `+tabela+` WHERE id = $1 FOR UPDATE`, id).Scan(&x); err != nil {
			if errors.Is(err, pgx.ErrNoRows) {
				return ErrNaoEncontrado
			}
			return fmt.Errorf("cadastros: lock %s: %w", tabela, err)
		}
		var usado bool
		if err := tx.QueryRow(ctx, emUso, id).Scan(&usado); err != nil {
			return fmt.Errorf("cadastros: check %s in use: %w", tabela, err)
		}
		if usado {
			return ErrEmUso
		}
		if _, err := tx.Exec(ctx, `DELETE FROM `+tabela+` WHERE id = $1`, id); err != nil {
			if code, _ := pgCode(err); code == "23503" {
				return ErrEmUso
			}
			return fmt.Errorf("cadastros: delete %s: %w", tabela, err)
		}
		return nil
	})
}

// ---- Alunos -----------------------------------------------------------------

// ListarAlunos returns the students of a class, by identifier.
func (s *Store) ListarAlunos(ctx context.Context, turmaID int64) ([]Aluno, error) {
	if _, err := s.ObterTurma(ctx, turmaID); err != nil {
		return nil, err
	}
	rows, err := s.db.Query(ctx,
		`SELECT id, turma_id, nome, identificador FROM alunos WHERE turma_id = $1 ORDER BY identificador, id`, turmaID)
	if err != nil {
		return nil, fmt.Errorf("cadastros: list students: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Aluno, error) {
		var a Aluno
		return a, r.Scan(&a.ID, &a.TurmaID, &a.Nome, &a.Identificador)
	})
	if err != nil {
		return nil, fmt.Errorf("cadastros: list students: %w", err)
	}
	return out, nil
}

func validarAluno(nome, identificador string) (string, string, error) {
	nome, err := ValidarNome(nome)
	if err != nil {
		return "", "", err
	}
	identificador, err = ValidarIdentificador(identificador)
	if err != nil {
		return "", "", err
	}
	return nome, identificador, nil
}

func erroAluno(err error, op string) error {
	switch code, _ := pgCode(err); code {
	case "23505":
		return ErrAlunoExistente
	case "23503":
		return ErrNaoEncontrado
	}
	return fmt.Errorf("cadastros: %s student: %w", op, err)
}

// CriarAluno adds a student to a class. The identifier is unique within the class.
func (s *Store) CriarAluno(ctx context.Context, turmaID int64, nome, identificador string) (Aluno, error) {
	nome, identificador, err := validarAluno(nome, identificador)
	if err != nil {
		return Aluno{}, err
	}
	a := Aluno{TurmaID: turmaID, Nome: nome, Identificador: identificador}
	err = s.db.QueryRow(ctx,
		`INSERT INTO alunos (turma_id, nome, identificador) VALUES ($1, $2, $3) RETURNING id`,
		turmaID, nome, identificador).Scan(&a.ID)
	if err != nil {
		return Aluno{}, erroAluno(err, "create")
	}
	return a, nil
}

// AlterarAluno changes a student, found only through the class it belongs to.
func (s *Store) AlterarAluno(ctx context.Context, turmaID, alunoID int64, nome, identificador string) (Aluno, error) {
	nome, identificador, err := validarAluno(nome, identificador)
	if err != nil {
		return Aluno{}, err
	}
	tag, err := s.db.Exec(ctx,
		`UPDATE alunos SET nome = $3, identificador = $4 WHERE id = $2 AND turma_id = $1`,
		turmaID, alunoID, nome, identificador)
	if err != nil {
		return Aluno{}, erroAluno(err, "update")
	}
	if tag.RowsAffected() == 0 {
		return Aluno{}, ErrNaoEncontrado
	}
	return Aluno{ID: alunoID, TurmaID: turmaID, Nome: nome, Identificador: identificador}, nil
}

// RemoverAluno deletes a student, found only through the class it belongs to.
func (s *Store) RemoverAluno(ctx context.Context, turmaID, alunoID int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM alunos WHERE id = $2 AND turma_id = $1`, turmaID, alunoID)
	if err != nil {
		return fmt.Errorf("cadastros: delete student: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNaoEncontrado
	}
	return nil
}

// ---- Professores e vínculos ------------------------------------------------

// ListarProfessores returns the users with the professor role and a confirmed
// e-mail (to pick in a link).
func (s *Store) ListarProfessores(ctx context.Context) ([]Professor, error) {
	return listarNomeados[Professor](ctx, s.db,
		`SELECT id, usuario FROM usuarios
		 WHERE papel = 'professor' AND email_confirmado_em IS NOT NULL ORDER BY usuario`,
		func(p *Professor) []any { return []any{&p.ID, &p.Usuario} })
}

const selectVinculos = `
	SELECT v.id, u.id, u.usuario, t.id, t.nome, d.id, d.nome
	FROM vinculos v
	JOIN usuarios u ON u.id = v.professor_id
	JOIN turmas t ON t.id = v.turma_id
	JOIN disciplinas d ON d.id = v.disciplina_id`

func scanVinculo(r pgx.Row) (Vinculo, error) {
	var v Vinculo
	err := r.Scan(&v.ID, &v.Professor.ID, &v.Professor.Usuario, &v.Turma.ID, &v.Turma.Nome,
		&v.Disciplina.ID, &v.Disciplina.Nome)
	return v, err
}

// ListarVinculos returns every teaching link with names.
func (s *Store) ListarVinculos(ctx context.Context) ([]Vinculo, error) {
	rows, err := s.db.Query(ctx, selectVinculos+` ORDER BY t.nome, d.nome, v.id`)
	if err != nil {
		return nil, fmt.Errorf("cadastros: list links: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Vinculo, error) { return scanVinculo(r) })
	if err != nil {
		return nil, fmt.Errorf("cadastros: list links: %w", err)
	}
	return out, nil
}

// CriarVinculo says professorID teaches disciplinaID in turmaID. A class + subject
// has one professor only (ErrVinculoExistente); only professors with a confirmed
// e-mail get links (ErrReferenciaInvalida otherwise; the database also refuses a
// link for an Administrator).
func (s *Store) CriarVinculo(ctx context.Context, professorID, turmaID, disciplinaID int64) (Vinculo, error) {
	if professorID <= 0 || turmaID <= 0 || disciplinaID <= 0 {
		return Vinculo{}, ErrReferenciaInvalida
	}
	var v Vinculo
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		var id int64
		err := tx.QueryRow(ctx,
			`INSERT INTO vinculos (professor_id, turma_id, disciplina_id)
			 SELECT u.id, $2, $3 FROM usuarios u
			 WHERE u.id = $1 AND u.papel = 'professor' AND u.email_confirmado_em IS NOT NULL
			 RETURNING id`,
			professorID, turmaID, disciplinaID).Scan(&id)
		switch code, constraint := pgCode(err); {
		case err == nil:
		case errors.Is(err, pgx.ErrNoRows), code == "23503":
			return ErrReferenciaInvalida
		case code == "23505" && constraint == "vinculos_turma_disciplina_key":
			return ErrVinculoExistente
		default:
			return fmt.Errorf("cadastros: create link: %w", err)
		}
		// Read back in the same transaction: the reply matches what was created.
		v, err = scanVinculo(tx.QueryRow(ctx, selectVinculos+` WHERE v.id = $1`, id))
		if err != nil {
			return fmt.Errorf("cadastros: read link: %w", err)
		}
		return nil
	})
	if err != nil {
		return Vinculo{}, err
	}
	return v, nil
}

// RemoverVinculo deletes a link. The professor loses access on the next request,
// since the policy reads links on every request.
func (s *Store) RemoverVinculo(ctx context.Context, id int64) error {
	tag, err := s.db.Exec(ctx, `DELETE FROM vinculos WHERE id = $1`, id)
	if err != nil {
		return fmt.Errorf("cadastros: delete link: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNaoEncontrado
	}
	return nil
}

func listarNomeados[T any](ctx context.Context, db *pgxpool.Pool, sql string, campos func(*T) []any) ([]T, error) {
	rows, err := db.Query(ctx, sql)
	if err != nil {
		return nil, fmt.Errorf("cadastros: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (T, error) {
		var v T
		return v, r.Scan(campos(&v)...)
	})
	if err != nil {
		return nil, fmt.Errorf("cadastros: list: %w", err)
	}
	return out, nil
}

// ---- Turmas do professor ----------------------------------------------------

// TurmaDoProfessor is a class the professor has links to: the subjects they teach
// there and the class's students (premissa "Granularidade do vínculo": a link to
// the class in any subject opens its students).
type TurmaDoProfessor struct {
	Turma       Turma
	Disciplinas []Disciplina
	Alunos      []Aluno
}

// ListarTurmasDoProfessor returns the classes of professorID's links, by name, each
// with its subjects (by name) and students (by identifier). No links gives an empty
// list. Both reads run in one read-only snapshot, so a link removed in between
// cannot leave students of a class that is no longer listed.
func (s *Store) ListarTurmasDoProfessor(ctx context.Context, professorID int64) ([]TurmaDoProfessor, error) {
	if professorID <= 0 {
		return nil, ErrDadosInvalidos
	}
	tx, err := s.db.BeginTx(ctx, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, fmt.Errorf("cadastros: professor classes: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	rows, err := tx.Query(ctx,
		`SELECT t.id, t.nome, d.id, d.nome
		 FROM vinculos v
		 JOIN turmas t ON t.id = v.turma_id
		 JOIN disciplinas d ON d.id = v.disciplina_id
		 WHERE v.professor_id = $1
		 ORDER BY t.nome, t.id, d.nome, d.id`, professorID)
	if err != nil {
		return nil, fmt.Errorf("cadastros: professor classes: %w", err)
	}
	out := []TurmaDoProfessor{}
	pos := map[int64]int{} // turma id -> index in out
	var t Turma
	var d Disciplina
	_, err = pgx.ForEachRow(rows, []any{&t.ID, &t.Nome, &d.ID, &d.Nome}, func() error {
		i, ok := pos[t.ID]
		if !ok {
			i = len(out)
			pos[t.ID] = i
			out = append(out, TurmaDoProfessor{Turma: t, Disciplinas: []Disciplina{}, Alunos: []Aluno{}})
		}
		out[i].Disciplinas = append(out[i].Disciplinas, d)
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cadastros: professor classes: %w", err)
	}
	if len(out) == 0 {
		return out, nil
	}

	rows, err = tx.Query(ctx,
		`SELECT a.id, a.turma_id, a.nome, a.identificador
		 FROM alunos a
		 WHERE a.turma_id IN (SELECT turma_id FROM vinculos WHERE professor_id = $1)
		 ORDER BY a.identificador, a.id`, professorID)
	if err != nil {
		return nil, fmt.Errorf("cadastros: professor students: %w", err)
	}
	var a Aluno
	_, err = pgx.ForEachRow(rows, []any{&a.ID, &a.TurmaID, &a.Nome, &a.Identificador}, func() error {
		if i, ok := pos[a.TurmaID]; ok {
			out[i].Alunos = append(out[i].Alunos, a)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("cadastros: professor students: %w", err)
	}
	return out, nil
}
