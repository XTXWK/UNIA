package cadastros_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

func TestValidarNome(t *testing.T) {
	ok := map[string]string{
		"Turma 1A":               "Turma 1A",
		"  Matemática  ":         "Matemática",
		strings.Repeat("á", 120): strings.Repeat("á", 120),
	}
	for in, want := range ok {
		got, err := cadastros.ValidarNome(in)
		if err != nil || got != want {
			t.Errorf("ValidarNome(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "   ", strings.Repeat("a", 121), "linha\nquebrada", "tab\tno meio", "nulo\x00",
		// Caracteres invisíveis de formato (Cf): enganam quem lê a lista.
		"\u202E10", "0\u200B1", "\uFEFFA", "a\u2066b",
	} {
		if _, err := cadastros.ValidarNome(in); !errors.Is(err, cadastros.ErrDadosInvalidos) {
			t.Errorf("ValidarNome(%q): err = %v, want ErrDadosInvalidos", in, err)
		}
	}
}

func TestValidarIdentificador(t *testing.T) {
	if got, err := cadastros.ValidarIdentificador(" 07 "); err != nil || got != "07" {
		t.Errorf("ValidarIdentificador(\" 07 \") = %q, %v", got, err)
	}
	for _, in := range []string{"", " ", strings.Repeat("1", 33), "a\rb", "\u202E10", "0\u200B1"} {
		if _, err := cadastros.ValidarIdentificador(in); !errors.Is(err, cadastros.ErrDadosInvalidos) {
			t.Errorf("ValidarIdentificador(%q): err = %v, want ErrDadosInvalidos", in, err)
		}
	}
}

func freshStore(t *testing.T) (*cadastros.Store, *pgxpool.Pool) {
	t.Helper()
	db := testdb.Fresh(t)
	if err := migrate.Up(context.Background(), db, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return cadastros.NewStore(db), db
}

// Usuários entram por convite (A2); aqui, direto no banco. Dados fictícios.
func usuario(t *testing.T, db *pgxpool.Pool, nome, papel string) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRow(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
		 VALUES ($1, $1 || '@example.com', 'x', $2, now()) RETURNING id`,
		nome, papel).Scan(&id); err != nil {
		t.Fatalf("usuário %s: %v", nome, err)
	}
	return id
}

// must falha o teste (com a pilha) se a operação de preparo der erro.
func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

func TestVinculoTurmaDisciplinaTemUmProfessorSo(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	profA, profB := usuario(t, db, "prof.a", "professor"), usuario(t, db, "prof.b", "professor")
	turma := must(s.CriarTurma(ctx, "Turma 1A"))
	mat := must(s.CriarDisciplina(ctx, "Matemática"))

	if _, err := s.CriarVinculo(ctx, profA, turma.ID, mat.ID); err != nil {
		t.Fatalf("primeiro vínculo: %v", err)
	}
	for _, prof := range []int64{profB, profA} {
		if _, err := s.CriarVinculo(ctx, prof, turma.ID, mat.ID); !errors.Is(err, cadastros.ErrVinculoExistente) {
			t.Errorf("segundo professor na mesma turma + disciplina: err = %v, want ErrVinculoExistente", err)
		}
	}
}

func TestProfessorTemVariosVinculos(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	prof := usuario(t, db, "prof.a", "professor")
	t1, t2 := must(s.CriarTurma(ctx, "Turma 1A")), must(s.CriarTurma(ctx, "Turma 2B"))
	mat, hist := must(s.CriarDisciplina(ctx, "Matemática")), must(s.CriarDisciplina(ctx, "História"))
	for _, v := range [][2]int64{{t1.ID, mat.ID}, {t1.ID, hist.ID}, {t2.ID, mat.ID}} {
		if _, err := s.CriarVinculo(ctx, prof, v[0], v[1]); err != nil {
			t.Fatalf("vínculo %v: %v", v, err)
		}
	}
	vs := must(s.ListarVinculos(ctx))
	if len(vs) != 3 {
		t.Fatalf("vínculos = %d, want 3", len(vs))
	}
	for _, v := range vs {
		if v.Professor.ID != prof || v.Professor.Usuario != "prof.a" || v.Turma.Nome == "" || v.Disciplina.Nome == "" {
			t.Errorf("vínculo incompleto: %+v", v)
		}
	}
}

func TestVinculoReferenciaInvalida(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	prof := usuario(t, db, "prof.a", "professor")
	admin := usuario(t, db, "admin.a", "administrador")
	turma := must(s.CriarTurma(ctx, "Turma 1A"))
	mat := must(s.CriarDisciplina(ctx, "Matemática"))
	casos := []struct {
		nome                 string
		prof, turma, discipl int64
	}{
		{"administrador não tem vínculo", admin, turma.ID, mat.ID},
		{"professor inexistente", 999999, turma.ID, mat.ID},
		{"turma inexistente", prof, 999999, mat.ID},
		{"disciplina inexistente", prof, turma.ID, 999999},
	}
	for _, c := range casos {
		if _, err := s.CriarVinculo(ctx, c.prof, c.turma, c.discipl); !errors.Is(err, cadastros.ErrReferenciaInvalida) {
			t.Errorf("%s: err = %v, want ErrReferenciaInvalida", c.nome, err)
		}
	}
}

func TestRemoverVinculo(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	prof := usuario(t, db, "prof.a", "professor")
	turma := must(s.CriarTurma(ctx, "Turma 1A"))
	mat := must(s.CriarDisciplina(ctx, "Matemática"))
	v := must(s.CriarVinculo(ctx, prof, turma.ID, mat.ID))
	if err := s.RemoverVinculo(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoverVinculo(ctx, v.ID); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("remover de novo: err = %v, want ErrNaoEncontrado", err)
	}
	// Liberada, a turma + disciplina aceita outro professor.
	outro := usuario(t, db, "prof.b", "professor")
	if _, err := s.CriarVinculo(ctx, outro, turma.ID, mat.ID); err != nil {
		t.Errorf("novo vínculo depois de remover: %v", err)
	}
}

func TestAlunosDaTurma(t *testing.T) {
	s, _ := freshStore(t)
	ctx := context.Background()
	t1, t2 := must(s.CriarTurma(ctx, "Turma 1A")), must(s.CriarTurma(ctx, "Turma 2B"))
	a := must(s.CriarAluno(ctx, t1.ID, "Aluno Fictício Um", "01"))
	must(s.CriarAluno(ctx, t2.ID, "Aluno Fictício Dois", "01")) // mesmo identificador, outra turma: ok

	if _, err := s.CriarAluno(ctx, t1.ID, "Outro Fictício", "01"); !errors.Is(err, cadastros.ErrAlunoExistente) {
		t.Errorf("identificador repetido na turma: err = %v, want ErrAlunoExistente", err)
	}
	if _, err := s.CriarAluno(ctx, 999999, "Fictício", "02"); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("turma inexistente: err = %v, want ErrNaoEncontrado", err)
	}
	if _, err := s.CriarAluno(ctx, t1.ID, " ", "02"); !errors.Is(err, cadastros.ErrDadosInvalidos) {
		t.Errorf("nome vazio: err = %v, want ErrDadosInvalidos", err)
	}

	lista := must(s.ListarAlunos(ctx, t1.ID))
	if len(lista) != 1 || lista[0].ID != a.ID {
		t.Errorf("alunos da turma 1 = %+v, want só %d", lista, a.ID)
	}
	if _, err := s.ListarAlunos(ctx, 999999); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("listar turma inexistente: err = %v", err)
	}

	// O aluno só é alterado ou removido pela turma a que pertence.
	if _, err := s.AlterarAluno(ctx, t2.ID, a.ID, "Trocado", "09"); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("alterar pela turma errada: err = %v, want ErrNaoEncontrado", err)
	}
	if err := s.RemoverAluno(ctx, t2.ID, a.ID); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("remover pela turma errada: err = %v, want ErrNaoEncontrado", err)
	}
	got := must(s.AlterarAluno(ctx, t1.ID, a.ID, "Aluno Fictício Renomeado", "03"))
	if got.Nome != "Aluno Fictício Renomeado" || got.Identificador != "03" || got.TurmaID != t1.ID {
		t.Errorf("alterado = %+v", got)
	}
	if err := s.RemoverAluno(ctx, t1.ID, a.ID); err != nil {
		t.Errorf("remover: %v", err)
	}
}

func TestTurmaEDisciplina(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	turma := must(s.CriarTurma(ctx, "  Turma 1A "))
	if turma.Nome != "Turma 1A" {
		t.Errorf("nome não normalizado: %q", turma.Nome)
	}
	if _, err := s.CriarTurma(ctx, ""); !errors.Is(err, cadastros.ErrDadosInvalidos) {
		t.Errorf("nome vazio: %v", err)
	}
	got := must(s.RenomearTurma(ctx, turma.ID, "Turma 1B"))
	if got.Nome != "Turma 1B" {
		t.Errorf("renomear: %+v", got)
	}
	if _, err := s.RenomearTurma(ctx, 999999, "X"); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("renomear inexistente: %v", err)
	}
	if _, err := s.ObterTurma(ctx, 999999); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("obter inexistente: %v", err)
	}
	mat := must(s.CriarDisciplina(ctx, "Matemática"))
	if _, err := s.RenomearDisciplina(ctx, mat.ID, "Matemática II"); err != nil {
		t.Error(err)
	}
	if ts := must(s.ListarTurmas(ctx)); len(ts) != 1 {
		t.Errorf("turmas = %+v", ts)
	}
	if ds := must(s.ListarDisciplinas(ctx)); len(ds) != 1 || ds[0].Nome != "Matemática II" {
		t.Errorf("disciplinas = %+v", ds)
	}

	// Em uso (vínculo ou aluno), não é removida: nada some em cascata sem querer.
	prof := usuario(t, db, "prof.a", "professor")
	v := must(s.CriarVinculo(ctx, prof, turma.ID, mat.ID))
	if err := s.RemoverTurma(ctx, turma.ID); !errors.Is(err, cadastros.ErrEmUso) {
		t.Errorf("remover turma com vínculo: %v, want ErrEmUso", err)
	}
	if err := s.RemoverDisciplina(ctx, mat.ID); !errors.Is(err, cadastros.ErrEmUso) {
		t.Errorf("remover disciplina com vínculo: %v, want ErrEmUso", err)
	}
	if err := s.RemoverVinculo(ctx, v.ID); err != nil {
		t.Fatal(err)
	}
	a := must(s.CriarAluno(ctx, turma.ID, "Aluno Fictício", "01"))
	if err := s.RemoverTurma(ctx, turma.ID); !errors.Is(err, cadastros.ErrEmUso) {
		t.Errorf("remover turma com aluno: %v, want ErrEmUso", err)
	}
	if err := s.RemoverAluno(ctx, turma.ID, a.ID); err != nil {
		t.Fatal(err)
	}
	if err := s.RemoverTurma(ctx, turma.ID); err != nil {
		t.Errorf("remover turma vazia: %v", err)
	}
	if err := s.RemoverDisciplina(ctx, mat.ID); err != nil {
		t.Errorf("remover disciplina sem vínculo: %v", err)
	}
	if err := s.RemoverTurma(ctx, turma.ID); !errors.Is(err, cadastros.ErrNaoEncontrado) {
		t.Errorf("remover de novo: %v", err)
	}
}

// Premissa (04/12/2026): só professor com e-mail confirmado aparece na lista e
// recebe vínculo.
func TestListarProfessoresSoProfessoresConfirmados(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	usuario(t, db, "prof.a", "professor")
	usuario(t, db, "admin.a", "administrador")
	pendente := usuario(t, db, "prof.pendente", "professor")
	if _, err := db.Exec(ctx, `UPDATE usuarios SET email_confirmado_em = NULL WHERE id = $1`, pendente); err != nil {
		t.Fatal(err)
	}
	ps := must(s.ListarProfessores(ctx))
	if len(ps) != 1 || ps[0].Usuario != "prof.a" {
		t.Errorf("professores = %+v, want só prof.a", ps)
	}
	turma := must(s.CriarTurma(ctx, "Turma 1A"))
	mat := must(s.CriarDisciplina(ctx, "Matemática"))
	if _, err := s.CriarVinculo(ctx, pendente, turma.ID, mat.ID); !errors.Is(err, cadastros.ErrReferenciaInvalida) {
		t.Errorf("vínculo para professor não confirmado: err = %v, want ErrReferenciaInvalida", err)
	}
}

// Nada some em cascata: nem por caminho que não passe pelo Store (0005).
func TestBancoRecusaRemocaoEmCascataEDadosForaDoLimite(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	prof := usuario(t, db, "prof.a", "professor")
	turma := must(s.CriarTurma(ctx, "Turma 1A"))
	mat := must(s.CriarDisciplina(ctx, "Matemática"))
	must(s.CriarVinculo(ctx, prof, turma.ID, mat.ID))
	for _, q := range []string{`DELETE FROM turmas WHERE id = $1`, `DELETE FROM disciplinas WHERE id = $1`} {
		id := turma.ID
		if strings.Contains(q, "disciplinas") {
			id = mat.ID
		}
		_, err := db.Exec(ctx, q, id)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "23503" {
			t.Errorf("%s com vínculo: err = %v, want 23503", q, err)
		}
	}
	for _, tabela := range []string{"turmas", "disciplinas"} {
		for _, nome := range []string{"", strings.Repeat("x", 121)} {
			if _, err := db.Exec(ctx, `INSERT INTO `+tabela+` (nome) VALUES ($1)`, nome); err == nil {
				t.Errorf("%s aceitou nome com %d caracteres", tabela, len(nome))
			}
		}
	}
}

// Remoção e inserção concorrentes: a remoção espera o vínculo ainda não
// confirmado e então o vê (ErrEmUso), sem apagar nada em silêncio.
func TestRemoverTurmaConcorrenteComNovoVinculo(t *testing.T) {
	s, db := freshStore(t)
	ctx := context.Background()
	prof := usuario(t, db, "prof.a", "professor")
	turma := must(s.CriarTurma(ctx, "Turma 1A"))
	mat := must(s.CriarDisciplina(ctx, "Matemática"))

	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`,
		prof, turma.ID, mat.ID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- s.RemoverTurma(ctx, turma.ID) }()
	select {
	case err := <-done:
		t.Fatalf("a remoção não esperou a inserção em andamento: %v", err)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, cadastros.ErrEmUso) {
		t.Errorf("remoção concorrente: err = %v, want ErrEmUso", err)
	}
	if vs := must(s.ListarVinculos(ctx)); len(vs) != 1 {
		t.Errorf("vínculos = %d, want 1 (nada apagado)", len(vs))
	}
}
