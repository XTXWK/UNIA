package inicio_test

import (
	"context"
	"io"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/inicio"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

type fixture struct {
	db                  *pgxpool.Pool
	profA, profB, admin int64
	turma1, turma2      int64
	mat, hist           int64
}

// Dados fictícios: profA leciona Matemática e História na turma 1; profB não tem
// vínculo; prof.pendente não confirmou o e-mail; a turma 1 tem 2 alunos, a 2 tem 1.
func novaFixture(t *testing.T) fixture {
	t.Helper()
	db := testdb.Fresh(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	q := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := db.QueryRow(ctx, sql+" RETURNING id", args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	user := `INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em) VALUES ($1, $1 || '@example.com', 'x', $2, now())`
	f := fixture{db: db}
	f.profA, f.profB, f.admin = q(user, "prof.a", "professor"), q(user, "prof.b", "professor"), q(user, "admin.a", "administrador")
	q(`INSERT INTO usuarios (usuario, email, senha_hash) VALUES ('prof.pendente', 'prof.pendente@example.com', 'x')`)
	f.turma1, f.turma2 = q(`INSERT INTO turmas (nome) VALUES ('Turma 1A')`), q(`INSERT INTO turmas (nome) VALUES ('Turma 2B')`)
	f.mat, f.hist = q(`INSERT INTO disciplinas (nome) VALUES ('Matemática')`), q(`INSERT INTO disciplinas (nome) VALUES ('História')`)
	q(`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`, f.profA, f.turma1, f.mat)
	q(`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`, f.profA, f.turma1, f.hist)
	for _, a := range []struct {
		turma int64
		ident string
	}{{f.turma1, "01"}, {f.turma1, "02"}, {f.turma2, "01"}} {
		q(`INSERT INTO alunos (turma_id, nome, identificador) VALUES ($1, 'Aluno Fictício', $2)`, a.turma, a.ident)
	}
	return f
}

func TestResumoProfessorSoDosProprioVinculos(t *testing.T) {
	f := novaFixture(t)
	s := inicio.NewStore(f.db)
	ctx := context.Background()

	r, err := s.ResumoProfessor(ctx, f.profA)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Vinculos) != 2 {
		t.Fatalf("vínculos do prof.a = %+v, want 2", r.Vinculos)
	}
	for _, v := range r.Vinculos {
		if v.Turma.ID != f.turma1 || v.Turma.Nome != "Turma 1A" || v.TotalAlunos != 2 {
			t.Errorf("vínculo = %+v, want turma 1 com 2 alunos", v)
		}
		if v.Disciplina.ID != f.mat && v.Disciplina.ID != f.hist {
			t.Errorf("disciplina inesperada: %+v", v.Disciplina)
		}
	}

	r, err = s.ResumoProfessor(ctx, f.profB)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Vinculos) != 0 || r.Vinculos == nil {
		t.Errorf("prof.b sem vínculo: %+v, want lista vazia (não nula)", r.Vinculos)
	}
}

func TestResumoAdministradorSoContagens(t *testing.T) {
	f := novaFixture(t)
	r, err := inicio.NewStore(f.db).ResumoAdministrador(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := inicio.ResumoAdministrador{
		Turmas: 2, Disciplinas: 2, Alunos: 3, Vinculos: 2,
		Professores:              2, // confirmados
		ProfessoresSemVinculo:    1, // prof.b
		ProfessoresNaoConfirmado: 1, // prof.pendente
		TurmasSemVinculo:         1, // turma 2
	}
	if r != want {
		t.Errorf("resumo = %+v, want %+v", r, want)
	}
}
