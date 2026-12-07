// Package seed fills a development database with fictitious data: one
// Administrator, three confirmed professors, three classes, three subjects, the
// teaching links and twelve students. It runs only when APP_ENV is exactly
// "desenvolvimento" and DATABASE_URL is local (see ValidarBanco), and takes the
// accounts' password from SEED_SENHA_DEV.
//
// It is idempotent: every record is looked up by its natural key and created only
// if missing. Existing rows are never changed; if one contradicts the seed (wrong
// role, unconfirmed e-mail, a link owned by another professor), it stops with
// ErrConflito and rolls everything back. A class or subject with a seed name is
// adopted only if its links are exactly the seed's; existing accounts keep their
// password.
package seed

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"unicode/utf8"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
)

// AmbienteDesenvolvimento is the only APP_ENV value the seed accepts.
const AmbienteDesenvolvimento = "desenvolvimento"

// Same limits as the sign-up password (internal/auth).
const (
	minSenha = 12
	maxSenha = 128
)

// The messages never carry the password.
var (
	ErrAmbiente = errors.New(`seed recusado: APP_ENV precisa ser exatamente "desenvolvimento"`)
	ErrSenha    = errors.New("seed recusado: SEED_SENHA_DEV precisa ter de 12 a 128 caracteres")
	ErrConflito = errors.New("seed recusado: dados existentes conflitam com o seed")
	ErrBanco    = errors.New(`seed recusado: DATABASE_URL precisa apontar para localhost, um IP de loopback ou o serviço "postgres" do Compose`)
)

// Config holds the password given to every seeded account.
type Config struct {
	Senha string
}

// Resumo counts the seed's records that were created and those already present.
type Resumo struct {
	Criados    int
	Existentes int
}

// ConfigDoAmbiente checks APP_ENV (first) and reads SEED_SENHA_DEV. It touches
// nothing else, so callers run it before opening a database connection.
func ConfigDoAmbiente(getenv func(string) string) (Config, error) {
	if getenv("APP_ENV") != AmbienteDesenvolvimento {
		return Config{}, ErrAmbiente
	}
	cfg := Config{Senha: getenv("SEED_SENHA_DEV")}
	if err := validarSenha(cfg.Senha); err != nil {
		return Config{}, err
	}
	return cfg, nil
}

func validarSenha(s string) error {
	if n := utf8.RuneCountInString(s); n < minSenha || n > maxSenha {
		return ErrSenha
	}
	return nil
}

// Fictitious data. E-mails use example.com, reserved for documentation.
const dominio = "@example.com"

type conta struct {
	usuario string
	papel   string
}

var (
	administrador = conta{"dev.admin", "administrador"}
	professores   = []conta{{"dev.prof1", "professor"}, {"dev.prof2", "professor"}, {"dev.prof3", "professor"}}
	turmas        = []string{"Turma Fictícia A", "Turma Fictícia B", "Turma Fictícia C"}
	disciplinas   = []string{"Disciplina Fictícia 1", "Disciplina Fictícia 2", "Disciplina Fictícia 3"}
)

// alunosPorTurma students per class: 3 × 4 = 12.
const alunosPorTurma = 4

// lockSeed serializes concurrent runs (pg_advisory_xact_lock key).
const lockSeed int64 = 0x5eed_de_0001

// Executar creates whatever is missing, in one transaction. Professor N teaches
// subject N in every class, so each class + subject has exactly one professor.
func Executar(ctx context.Context, db *pgxpool.Pool, cfg Config) (Resumo, error) {
	if err := validarSenha(cfg.Senha); err != nil {
		return Resumo{}, err
	}
	var r Resumo
	err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		r = Resumo{}
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1)`, lockSeed); err != nil {
			return fmt.Errorf("seed: lock: %w", err)
		}
		s := &execucao{ctx: ctx, tx: tx, senha: cfg.Senha, r: &r}

		if _, err := s.usuario(administrador); err != nil {
			return err
		}
		profIDs := make([]int64, len(professores))
		for i, p := range professores {
			id, err := s.usuario(p)
			if err != nil {
				return err
			}
			profIDs[i] = id
		}
		turmaIDs := make([]int64, len(turmas))
		for i, nome := range turmas {
			id, err := s.nomeado("turmas", nome, profIDs, len(disciplinas))
			if err != nil {
				return err
			}
			turmaIDs[i] = id
		}
		discIDs := make([]int64, len(disciplinas))
		for i, nome := range disciplinas {
			id, err := s.nomeado("disciplinas", nome, profIDs, len(turmas))
			if err != nil {
				return err
			}
			discIDs[i] = id
		}
		for _, t := range turmaIDs {
			for i, d := range discIDs {
				if err := s.vinculo(profIDs[i], t, d); err != nil {
					return err
				}
			}
		}
		for i, t := range turmaIDs {
			for j := 1; j <= alunosPorTurma; j++ {
				nome := fmt.Sprintf("Aluno Fictício %02d", i*alunosPorTurma+j)
				if err := s.aluno(t, nome, strconv.Itoa(j)); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return Resumo{}, err
	}
	return r, nil
}

type execucao struct {
	ctx   context.Context
	tx    pgx.Tx
	senha string
	r     *Resumo
}

// usuario returns the id of the account, creating it with a confirmed e-mail.
func (s *execucao) usuario(c conta) (int64, error) {
	email := c.usuario + dominio
	var (
		id         int64
		papel, em  string
		confirmado bool
	)
	err := s.tx.QueryRow(s.ctx,
		`SELECT id, papel, email, email_confirmado_em IS NOT NULL FROM usuarios WHERE usuario = $1`,
		c.usuario).Scan(&id, &papel, &em, &confirmado)
	switch {
	case err == nil:
		if papel != c.papel || em != email || !confirmado {
			return 0, fmt.Errorf("%w: o usuário %s já existe com outro papel, outro e-mail ou sem confirmação", ErrConflito, c.usuario)
		}
		s.r.Existentes++
		return id, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, fmt.Errorf("seed: read user: %w", err)
	}

	var emUso bool
	if err := s.tx.QueryRow(s.ctx, `SELECT EXISTS (SELECT 1 FROM usuarios WHERE email = $1)`, email).Scan(&emUso); err != nil {
		return 0, fmt.Errorf("seed: read e-mail: %w", err)
	}
	if emUso {
		return 0, fmt.Errorf("%w: o e-mail de %s já pertence a outro usuário", ErrConflito, c.usuario)
	}
	hash, err := auth.HashPassword(s.senha)
	if err != nil {
		return 0, fmt.Errorf("seed: hash: %w", err)
	}
	if err := s.tx.QueryRow(s.ctx,
		`INSERT INTO usuarios (usuario, email, senha_hash, papel, email_confirmado_em)
		 VALUES ($1, $2, $3, $4, now()) RETURNING id`,
		c.usuario, email, hash, c.papel).Scan(&id); err != nil {
		return 0, fmt.Errorf("seed: create user: %w", err)
	}
	s.r.Criados++
	return id, nil
}

// colunaVinculo maps the only tables nomeado accepts to their column in vinculos.
// The table name is concatenated into SQL, so it never comes from outside this map.
var colunaVinculo = map[string]string{"turmas": "turma_id", "disciplinas": "disciplina_id"}

// nomeado returns the id of the class or subject with this exact name (the oldest,
// since names may repeat), creating it if missing.
//
// An existing one is adopted only if it looks like the seed's own: at least
// vinculosDoSeed links (a seed class has one per subject, a seed subject one per
// class) and no link to anyone but the seed professors. Otherwise a shared-password seed account would
// gain access to data that is not the seed's, so it is ErrConflito.
func (s *execucao) nomeado(tabela, nome string, profIDs []int64, vinculosDoSeed int) (int64, error) {
	coluna, ok := colunaVinculo[tabela]
	if !ok {
		return 0, fmt.Errorf("seed: tabela não permitida: %q", tabela)
	}
	var id int64
	err := s.tx.QueryRow(s.ctx, `SELECT id FROM `+tabela+` WHERE nome = $1 ORDER BY id LIMIT 1`, nome).Scan(&id)
	switch {
	case err == nil:
		var doSeed, outros int
		if err := s.tx.QueryRow(s.ctx,
			`SELECT count(*) FILTER (WHERE professor_id = ANY($2)), count(*) FILTER (WHERE professor_id <> ALL($2))
			 FROM vinculos WHERE `+coluna+` = $1`, id, profIDs).Scan(&doSeed, &outros); err != nil {
			return 0, fmt.Errorf("seed: read links of %s: %w", tabela, err)
		}
		if outros > 0 || doSeed < vinculosDoSeed {
			return 0, fmt.Errorf("%w: %q já existe e não tem só os vínculos do seed", ErrConflito, nome)
		}
		s.r.Existentes++
		return id, nil
	case !errors.Is(err, pgx.ErrNoRows):
		return 0, fmt.Errorf("seed: read %s: %w", tabela, err)
	}
	if err := s.tx.QueryRow(s.ctx, `INSERT INTO `+tabela+` (nome) VALUES ($1) RETURNING id`, nome).Scan(&id); err != nil {
		return 0, fmt.Errorf("seed: create %s: %w", tabela, err)
	}
	s.r.Criados++
	return id, nil
}

func (s *execucao) vinculo(professorID, turmaID, disciplinaID int64) error {
	var atual int64
	err := s.tx.QueryRow(s.ctx,
		`SELECT professor_id FROM vinculos WHERE turma_id = $1 AND disciplina_id = $2`,
		turmaID, disciplinaID).Scan(&atual)
	switch {
	case err == nil:
		if atual != professorID {
			return fmt.Errorf("%w: uma turma + disciplina do seed já tem outro professor", ErrConflito)
		}
		s.r.Existentes++
		return nil
	case !errors.Is(err, pgx.ErrNoRows):
		return fmt.Errorf("seed: read link: %w", err)
	}
	if _, err := s.tx.Exec(s.ctx,
		`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3)`,
		professorID, turmaID, disciplinaID); err != nil {
		return fmt.Errorf("seed: create link: %w", err)
	}
	s.r.Criados++
	return nil
}

// aluno creates the student if the class has no one with this identifier. An
// existing student keeps its name.
func (s *execucao) aluno(turmaID int64, nome, identificador string) error {
	tag, err := s.tx.Exec(s.ctx,
		`INSERT INTO alunos (turma_id, nome, identificador) VALUES ($1, $2, $3)
		 ON CONFLICT (turma_id, identificador) DO NOTHING`,
		turmaID, nome, identificador)
	if err != nil {
		return fmt.Errorf("seed: create student: %w", err)
	}
	if tag.RowsAffected() == 1 {
		s.r.Criados++
	} else {
		s.r.Existentes++
	}
	return nil
}
