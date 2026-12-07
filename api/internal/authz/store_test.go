package authz_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

func freshDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	db := testdb.Fresh(t)
	if err := migrate.Up(context.Background(), db, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

// Fixtures: os cadastros chegam na A3b, então os testes inserem direto no banco.
// Dados fictícios.
func inserirUsuario(t *testing.T, db *pgxpool.Pool, usuario, papel string) int64 {
	t.Helper()
	var id int64
	err := db.QueryRow(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash, papel) VALUES ($1, $1 || '@example.com', 'x', $2) RETURNING id`,
		usuario, papel).Scan(&id)
	if err != nil {
		t.Fatalf("inserir usuário %s: %v", usuario, err)
	}
	return id
}

func inserir(t *testing.T, db *pgxpool.Pool, tabela, nome string) int64 {
	t.Helper()
	var id int64
	// tabela vem só das constantes deste arquivo.
	if err := db.QueryRow(context.Background(),
		`INSERT INTO `+tabela+` (nome) VALUES ($1) RETURNING id`, nome).Scan(&id); err != nil {
		t.Fatalf("inserir em %s: %v", tabela, err)
	}
	return id
}

func vincular(db *pgxpool.Pool, professor, turma, disciplina int64) error {
	_, err := db.Exec(context.Background(),
		`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`, professor, turma, disciplina)
	return err
}

func pgCode(err error) string {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) {
		return pgErr.Code
	}
	return ""
}

func TestCarregarSujeito(t *testing.T) {
	db := freshDB(t)
	ctx := context.Background()
	store := authz.NewStore(db)

	prof := inserirUsuario(t, db, "prof.a", "professor")
	admin := inserirUsuario(t, db, "admin.a", "administrador")
	t1, t2 := inserir(t, db, "turmas", "Turma 1A"), inserir(t, db, "turmas", "Turma 2B")
	mat := inserir(t, db, "disciplinas", "Matemática")
	for _, turma := range []int64{t1, t2} {
		if err := vincular(db, prof, turma, mat); err != nil {
			t.Fatalf("vincular: %v", err)
		}
	}

	s, err := store.CarregarSujeito(ctx, prof)
	if err != nil {
		t.Fatalf("CarregarSujeito(prof): %v", err)
	}
	if s.UsuarioID != prof || s.Papel != authz.Professor || len(s.Vinculos) != 2 {
		t.Fatalf("sujeito do professor = %+v", s)
	}
	if !slices.Contains(s.Vinculos, authz.Vinculo{TurmaID: t2, DisciplinaID: mat}) {
		t.Errorf("faltou o vínculo turma 2 + matemática: %+v", s.Vinculos)
	}

	s, err = store.CarregarSujeito(ctx, admin)
	if err != nil || s.Papel != authz.Administrador || len(s.Vinculos) != 0 {
		t.Fatalf("sujeito do administrador = %+v, err=%v", s, err)
	}

	if _, err := store.CarregarSujeito(ctx, 999999); !errors.Is(err, authz.ErrNegado) {
		t.Errorf("usuário inexistente deveria dar ErrNegado, veio %v", err)
	}

	// Remover o vínculo vale na próxima carga (lida a cada requisição).
	if _, err := db.Exec(ctx, `DELETE FROM vinculos WHERE turma_id = $1`, t1); err != nil {
		t.Fatalf("delete: %v", err)
	}
	s, _ = store.CarregarSujeito(ctx, prof)
	if len(s.Vinculos) != 1 || s.Vinculos[0].TurmaID != t2 {
		t.Errorf("depois de remover, vínculos = %+v", s.Vinculos)
	}
}

func TestUmProfessorPorTurmaEDisciplina(t *testing.T) {
	db := freshDB(t)
	a, b := inserirUsuario(t, db, "prof.a", "professor"), inserirUsuario(t, db, "prof.b", "professor")
	turma, disc := inserir(t, db, "turmas", "Turma 1A"), inserir(t, db, "disciplinas", "História")
	if err := vincular(db, a, turma, disc); err != nil {
		t.Fatalf("primeiro vínculo: %v", err)
	}
	if err := vincular(db, b, turma, disc); pgCode(err) != "23505" {
		t.Errorf("segundo professor na mesma turma + disciplina deveria violar unique, veio %v", err)
	}
	if err := vincular(db, a, turma, disc); pgCode(err) != "23505" {
		t.Errorf("vínculo repetido deveria violar unique, veio %v", err)
	}
}

func TestAdministradorNaoTemVinculo(t *testing.T) {
	db := freshDB(t)
	ctx := context.Background()
	store := authz.NewStore(db)
	admin := inserirUsuario(t, db, "admin.a", "administrador")
	prof := inserirUsuario(t, db, "prof.a", "professor")
	turma, disc := inserir(t, db, "turmas", "Turma 1A"), inserir(t, db, "disciplinas", "Física")

	if err := vincular(db, admin, turma, disc); pgCode(err) != "23503" {
		t.Errorf("vínculo de Administrador deveria violar a FK de papel, veio %v", err)
	}
	if _, err := db.Exec(ctx,
		`INSERT INTO vinculos (professor_id, professor_papel, turma_id, disciplina_id) VALUES ($1, 'administrador', $2, $3)`,
		admin, turma, disc); err == nil {
		t.Error("professor_papel diferente de 'professor' deveria ser recusado")
	}

	if err := vincular(db, prof, turma, disc); err != nil {
		t.Fatalf("vincular professor: %v", err)
	}
	if err := store.DefinirPapel(ctx, "prof.a", authz.Administrador); !errors.Is(err, authz.ErrPossuiVinculos) {
		t.Errorf("promover professor vinculado deveria dar ErrPossuiVinculos, veio %v", err)
	}
	if _, err := db.Exec(ctx, `UPDATE usuarios SET papel = 'administrador' WHERE id = $1`, prof); pgCode(err) != "23503" {
		t.Errorf("o banco deveria recusar promover professor vinculado, veio %v", err)
	}
}

func TestDefinirPapel(t *testing.T) {
	db := freshDB(t)
	ctx := context.Background()
	store := authz.NewStore(db)
	id := inserirUsuario(t, db, "pessoa.a", "professor")

	if err := store.DefinirPapel(ctx, " Pessoa.A ", authz.Administrador); err != nil {
		t.Fatalf("DefinirPapel: %v", err)
	}
	s, _ := store.CarregarSujeito(ctx, id)
	if s.Papel != authz.Administrador {
		t.Errorf("papel = %v, want administrador", s.Papel)
	}
	if err := store.DefinirPapel(ctx, "ninguem", authz.Professor); !errors.Is(err, authz.ErrUsuarioNaoEncontrado) {
		t.Errorf("usuário inexistente: %v", err)
	}
	if err := store.DefinirPapel(ctx, "pessoa.a", authz.Papel(0)); err == nil {
		t.Error("papel inválido deveria ser recusado")
	}
}

func TestNovoUsuarioEProfessor(t *testing.T) {
	db := freshDB(t)
	var id int64
	if err := db.QueryRow(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash) VALUES ('novo', 'novo@example.com', 'x') RETURNING id`).Scan(&id); err != nil {
		t.Fatalf("insert: %v", err)
	}
	s, err := authz.NewStore(db).CarregarSujeito(context.Background(), id)
	if err != nil || s.Papel != authz.Professor {
		t.Errorf("papel padrão = %v (err=%v), want professor", s.Papel, err)
	}
	if _, err := db.Exec(context.Background(), `UPDATE usuarios SET papel = 'aluno' WHERE id = $1`, id); pgCode(err) != "23514" {
		t.Errorf("papel fora da lista deveria violar o CHECK, veio %v", err)
	}
}
