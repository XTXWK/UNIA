package seed_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/seed"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

// senhaTeste gera uma senha aleatória a cada execução: nenhuma senha fica no código.
func senhaTeste(t *testing.T) string {
	t.Helper()
	b := make([]byte, 12)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

func TestConfigDoAmbiente(t *testing.T) {
	senha := senhaTeste(t)
	casos := []struct {
		nome    string
		vars    map[string]string
		wantErr error
	}{
		{"desenvolvimento com senha", map[string]string{"APP_ENV": "desenvolvimento", "SEED_SENHA_DEV": senha}, nil},
		{"APP_ENV ausente", map[string]string{"SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"APP_ENV vazio", map[string]string{"APP_ENV": "", "SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"producao", map[string]string{"APP_ENV": "producao", "SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"production", map[string]string{"APP_ENV": "production", "SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"outro valor", map[string]string{"APP_ENV": "teste", "SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"maiúsculas não valem", map[string]string{"APP_ENV": "DESENVOLVIMENTO", "SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"com espaços não vale", map[string]string{"APP_ENV": " desenvolvimento ", "SEED_SENHA_DEV": senha}, seed.ErrAmbiente},
		{"ambiente errado vem antes da senha", map[string]string{"APP_ENV": "producao"}, seed.ErrAmbiente},
		{"senha ausente", map[string]string{"APP_ENV": "desenvolvimento"}, seed.ErrSenha},
		{"senha curta", map[string]string{"APP_ENV": "desenvolvimento", "SEED_SENHA_DEV": "curta-11chr"}, seed.ErrSenha},
		{"senha longa", map[string]string{"APP_ENV": "desenvolvimento", "SEED_SENHA_DEV": strings.Repeat("a", 129)}, seed.ErrSenha},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			cfg, err := seed.ConfigDoAmbiente(env(c.vars))
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, quer %v", err, c.wantErr)
			}
			if err != nil {
				if v := c.vars["SEED_SENHA_DEV"]; v != "" && strings.Contains(err.Error(), v) {
					t.Fatal("a mensagem de erro contém a senha")
				}
				return
			}
			if cfg.Senha != senha {
				t.Fatal("senha não lida da variável")
			}
		})
	}
}

func TestSenhaNoLimiteAceita(t *testing.T) {
	for _, s := range []string{strings.Repeat("a", 12), strings.Repeat("é", 128)} {
		if _, err := seed.ConfigDoAmbiente(env(map[string]string{"APP_ENV": "desenvolvimento", "SEED_SENHA_DEV": s})); err != nil {
			t.Fatalf("senha de %d caracteres recusada: %v", len([]rune(s)), err)
		}
	}
}

func freshDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	db := testdb.Fresh(t)
	if err := migrate.Up(context.Background(), db, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	return db
}

func contar(t *testing.T, db *pgxpool.Pool, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := db.QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

func TestExecutarCriaDadosFicticios(t *testing.T) {
	db := freshDB(t)
	ctx := context.Background()
	senha := senhaTeste(t)

	res, err := seed.Executar(ctx, db, seed.Config{Senha: senha})
	if err != nil {
		t.Fatalf("Executar: %v", err)
	}
	if res.Criados != 4+3+3+9+12 || res.Existentes != 0 {
		t.Fatalf("resumo = %+v", res)
	}

	if n := contar(t, db, `SELECT count(*) FROM usuarios WHERE papel = 'administrador'`); n != 1 {
		t.Fatalf("administradores = %d", n)
	}
	if n := contar(t, db, `SELECT count(*) FROM usuarios WHERE papel = 'professor' AND email_confirmado_em IS NOT NULL`); n != 3 {
		t.Fatalf("professores confirmados = %d", n)
	}
	if n := contar(t, db, `SELECT count(*) FROM usuarios WHERE email_confirmado_em IS NULL`); n != 0 {
		t.Fatalf("usuários sem confirmação = %d", n)
	}
	if n := contar(t, db, `SELECT count(*) FROM usuarios WHERE email NOT LIKE '%@example.com'`); n != 0 {
		t.Fatalf("e-mails fora de example.com = %d", n)
	}
	if n := contar(t, db, `SELECT count(*) FROM turmas WHERE nome LIKE '%Fictícia%'`); n != 3 {
		t.Fatalf("turmas = %d", n)
	}
	if n := contar(t, db, `SELECT count(*) FROM disciplinas WHERE nome LIKE '%Fictícia%'`); n != 3 {
		t.Fatalf("disciplinas = %d", n)
	}
	if n := contar(t, db, `SELECT count(*) FROM alunos WHERE nome LIKE '%Fictício%'`); n != 12 {
		t.Fatalf("alunos = %d", n)
	}
	if n := contar(t, db, `SELECT count(DISTINCT turma_id) FROM alunos`); n != 3 {
		t.Fatalf("turmas com alunos = %d", n)
	}
	// Toda combinação turma + disciplina tem exatamente um professor.
	if n := contar(t, db, `SELECT count(*) FROM vinculos`); n != 9 {
		t.Fatalf("vínculos = %d", n)
	}
	if n := contar(t, db, `
		SELECT count(*) FROM turmas t CROSS JOIN disciplinas d
		WHERE (SELECT count(*) FROM vinculos v WHERE v.turma_id = t.id AND v.disciplina_id = d.id) <> 1`); n != 0 {
		t.Fatalf("combinações sem exatamente um professor = %d", n)
	}
	if n := contar(t, db, `SELECT count(DISTINCT professor_id) FROM vinculos`); n != 3 {
		t.Fatalf("professores com vínculo = %d", n)
	}

	// A senha da variável abre todas as contas e não fica em texto puro.
	rows, err := db.Query(ctx, `SELECT usuario, senha_hash FROM usuarios`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var usuario, hash string
		if err := rows.Scan(&usuario, &hash); err != nil {
			t.Fatal(err)
		}
		if strings.Contains(hash, senha) {
			t.Fatalf("%s: senha em texto puro", usuario)
		}
		ok, err := auth.VerifyPassword(hash, senha)
		if err != nil || !ok {
			t.Fatalf("%s: senha não confere (%v)", usuario, err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

func TestExecutarIdempotente(t *testing.T) {
	db := freshDB(t)
	ctx := context.Background()

	if _, err := seed.Executar(ctx, db, seed.Config{Senha: senhaTeste(t)}); err != nil {
		t.Fatalf("primeira execução: %v", err)
	}
	var hashAntes string
	if err := db.QueryRow(ctx, `SELECT string_agg(senha_hash, ',' ORDER BY id) FROM usuarios`).Scan(&hashAntes); err != nil {
		t.Fatal(err)
	}

	// Segunda execução, até com outra senha: não duplica nem altera o que existe.
	res, err := seed.Executar(ctx, db, seed.Config{Senha: senhaTeste(t)})
	if err != nil {
		t.Fatalf("segunda execução: %v", err)
	}
	if res.Criados != 0 || res.Existentes != 4+3+3+9+12 {
		t.Fatalf("resumo = %+v", res)
	}
	var hashDepois string
	if err := db.QueryRow(ctx, `SELECT string_agg(senha_hash, ',' ORDER BY id) FROM usuarios`).Scan(&hashDepois); err != nil {
		t.Fatal(err)
	}
	if hashAntes != hashDepois {
		t.Fatal("a segunda execução trocou senhas")
	}
	for tabela, quer := range map[string]int{"usuarios": 4, "turmas": 3, "disciplinas": 3, "vinculos": 9, "alunos": 12} {
		if n := contar(t, db, `SELECT count(*) FROM `+tabela); n != quer {
			t.Fatalf("%s = %d, quer %d", tabela, n, quer)
		}
	}
}

func TestExecutarCompletaOQueFalta(t *testing.T) {
	db := freshDB(t)
	ctx := context.Background()
	if _, err := seed.Executar(ctx, db, seed.Config{Senha: senhaTeste(t)}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `DELETE FROM alunos WHERE identificador = '1'`); err != nil {
		t.Fatal(err)
	}
	res, err := seed.Executar(ctx, db, seed.Config{Senha: senhaTeste(t)})
	if err != nil {
		t.Fatal(err)
	}
	if res.Criados != 3 {
		t.Fatalf("criados = %d, quer 3 alunos repostos", res.Criados)
	}
}

func TestExecutarRecusaConflitoSemSobrescrever(t *testing.T) {
	ctx := context.Background()
	casos := []struct {
		nome    string
		preparo string
	}{
		{"administrador do seed existe como professor",
			`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
			 VALUES ('dev.admin', 'outro.admin@example.com', 'x', 'professor', now())`},
		{"professor do seed existe como administrador",
			`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
			 VALUES ('dev.prof1', 'outro.prof1@example.com', 'x', 'administrador', now())`},
		{"professor do seed sem e-mail confirmado",
			`INSERT INTO usuarios (usuario, email, senha_hash, papel)
			 VALUES ('dev.prof2', 'outro.prof2@example.com', 'x', 'professor')`},
		{"e-mail do seed usado por outro usuário",
			`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
			 VALUES ('outra.pessoa', 'dev.prof3@example.com', 'x', 'professor', now())`},
		{"turma + disciplina do seed com outro professor",
			`WITH u AS (INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
			            VALUES ('outro.prof', 'outro.prof@example.com', 'x', 'professor', now()) RETURNING id),
			      t AS (INSERT INTO turmas (nome) VALUES ('Turma Fictícia A') RETURNING id),
			      d AS (INSERT INTO disciplinas (nome) VALUES ('Disciplina Fictícia 1') RETURNING id)
			 INSERT INTO vinculos (professor_id, turma_id, disciplina_id) SELECT u.id, t.id, d.id FROM u, t, d`},
		// Turma ou disciplina com o nome do seed que não foi criada por ele não é adotada:
		// senão uma conta de senha compartilhada ganharia vínculo com dados que não são do seed.
		{"turma com o nome do seed sem vínculos, com aluno",
			`WITH t AS (INSERT INTO turmas (nome) VALUES ('Turma Fictícia A') RETURNING id)
			 INSERT INTO alunos (turma_id, nome, identificador) SELECT id, 'Pessoa Fictícia Fora do Seed', '99' FROM t`},
		{"disciplina com o nome do seed sem vínculos",
			`INSERT INTO disciplinas (nome) VALUES ('Disciplina Fictícia 2')`},
		{"disciplina com o nome do seed com vínculo de outro professor em outra turma",
			`WITH u AS (INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
			            VALUES ('outro.prof', 'outro.prof@example.com', 'x', 'professor', now()) RETURNING id),
			      t AS (INSERT INTO turmas (nome) VALUES ('Turma de Outra Pessoa') RETURNING id),
			      d AS (INSERT INTO disciplinas (nome) VALUES ('Disciplina Fictícia 3') RETURNING id)
			 INSERT INTO vinculos (professor_id, turma_id, disciplina_id) SELECT u.id, t.id, d.id FROM u, t, d`},
	}
	for _, c := range casos {
		t.Run(c.nome, func(t *testing.T) {
			db := freshDB(t)
			if _, err := db.Exec(ctx, c.preparo); err != nil {
				t.Fatalf("preparo: %v", err)
			}
			var antes string
			estado := `SELECT coalesce((SELECT string_agg(usuario || papel || coalesce(email_confirmado_em::text, '-'), ',' ORDER BY id) FROM usuarios), '') ||
			                  (SELECT count(*) FROM turmas)::text || (SELECT count(*) FROM vinculos)::text || (SELECT count(*) FROM alunos)::text`
			if err := db.QueryRow(ctx, estado).Scan(&antes); err != nil {
				t.Fatal(err)
			}
			_, err := seed.Executar(ctx, db, seed.Config{Senha: senhaTeste(t)})
			if !errors.Is(err, seed.ErrConflito) {
				t.Fatalf("err = %v, quer ErrConflito", err)
			}
			var depois string
			if err := db.QueryRow(ctx, estado).Scan(&depois); err != nil {
				t.Fatal(err)
			}
			if antes != depois {
				t.Fatalf("o seed alterou dados num conflito:\nantes  %s\ndepois %s", antes, depois)
			}
		})
	}
}

func TestExecutarRecusaSenhaInvalida(t *testing.T) {
	// Executar valida a senha também, para quem o chamar sem ConfigDoAmbiente.
	if _, err := seed.Executar(context.Background(), nil, seed.Config{Senha: "curta"}); !errors.Is(err, seed.ErrSenha) {
		t.Fatalf("err = %v, quer ErrSenha", err)
	}
}
