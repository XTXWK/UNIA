// Package inicio builds the home-screen summaries (RF07): one per role, each with
// only what that screen needs. The Administrator's summary is counts of the
// registry and nothing else; it never carries exam content.
package inicio

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Turma is a class as the professor's home screen shows it.
type Turma struct {
	ID   int64
	Nome string
}

// Disciplina is a subject as the professor's home screen shows it.
type Disciplina struct {
	ID   int64
	Nome string
}

// VinculoDoProfessor is one class + subject the professor teaches.
type VinculoDoProfessor struct {
	ID          int64
	Turma       Turma
	Disciplina  Disciplina
	TotalAlunos int64
}

// ResumoProfessor is the professor's home screen: their own links only.
type ResumoProfessor struct {
	Vinculos []VinculoDoProfessor
}

// ResumoAdministrador is the Administrator's home screen: registry counts only.
type ResumoAdministrador struct {
	Turmas                   int64
	Disciplinas              int64
	Alunos                   int64
	Professores              int64 // with a confirmed e-mail
	Vinculos                 int64
	ProfessoresSemVinculo    int64 // confirmed, with no link
	ProfessoresNaoConfirmado int64 // e-mail not confirmed yet
	TurmasSemVinculo         int64 // classes with no professor in any subject
}

// Store reads the summaries from Postgres.
type Store struct {
	db *pgxpool.Pool
}

// NewStore returns a Store over db.
func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// ResumoProfessor returns the links of professorID. The caller passes the id of the
// authenticated subject, never one taken from the request.
func (s *Store) ResumoProfessor(ctx context.Context, professorID int64) (ResumoProfessor, error) {
	rows, err := s.db.Query(ctx,
		`SELECT v.id, t.id, t.nome, d.id, d.nome,
		        (SELECT count(*) FROM alunos a WHERE a.turma_id = t.id)
		 FROM vinculos v
		 JOIN turmas t ON t.id = v.turma_id
		 JOIN disciplinas d ON d.id = v.disciplina_id
		 WHERE v.professor_id = $1
		 ORDER BY t.nome, d.nome, v.id`, professorID)
	if err != nil {
		return ResumoProfessor{}, fmt.Errorf("inicio: professor summary: %w", err)
	}
	vs, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (VinculoDoProfessor, error) {
		var v VinculoDoProfessor
		err := r.Scan(&v.ID, &v.Turma.ID, &v.Turma.Nome, &v.Disciplina.ID, &v.Disciplina.Nome, &v.TotalAlunos)
		return v, err
	})
	if err != nil {
		return ResumoProfessor{}, fmt.Errorf("inicio: professor summary: %w", err)
	}
	if vs == nil {
		vs = []VinculoDoProfessor{}
	}
	return ResumoProfessor{Vinculos: vs}, nil
}

// ResumoAdministrador returns the registry counts, from one snapshot.
func (s *Store) ResumoAdministrador(ctx context.Context) (ResumoAdministrador, error) {
	var r ResumoAdministrador
	err := s.db.QueryRow(ctx,
		`SELECT
		    (SELECT count(*) FROM turmas),
		    (SELECT count(*) FROM disciplinas),
		    (SELECT count(*) FROM alunos),
		    (SELECT count(*) FROM usuarios WHERE papel = 'professor' AND email_confirmado_em IS NOT NULL),
		    (SELECT count(*) FROM vinculos),
		    (SELECT count(*) FROM usuarios u WHERE u.papel = 'professor' AND u.email_confirmado_em IS NOT NULL
		        AND NOT EXISTS (SELECT 1 FROM vinculos v WHERE v.professor_id = u.id)),
		    (SELECT count(*) FROM usuarios WHERE papel = 'professor' AND email_confirmado_em IS NULL),
		    (SELECT count(*) FROM turmas t WHERE NOT EXISTS (SELECT 1 FROM vinculos v WHERE v.turma_id = t.id))`,
	).Scan(&r.Turmas, &r.Disciplinas, &r.Alunos, &r.Professores, &r.Vinculos,
		&r.ProfessoresSemVinculo, &r.ProfessoresNaoConfirmado, &r.TurmasSemVinculo)
	if err != nil {
		return ResumoAdministrador{}, fmt.Errorf("inicio: administrator summary: %w", err)
	}
	return r, nil
}
