package authz

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

var (
	// ErrUsuarioNaoEncontrado means no user has the given name.
	ErrUsuarioNaoEncontrado = errors.New("authz: usuário não encontrado")
	// ErrPossuiVinculos means a professor with teaching links cannot become Administrator.
	ErrPossuiVinculos = errors.New("authz: usuário tem vínculos; remova-os antes de mudar o papel")
	// ErrPapelInvalido means the role is not one of Papeis().
	ErrPapelInvalido = errors.New("authz: papel inválido")
)

// Store reads roles and teaching links from Postgres.
type Store struct {
	db *pgxpool.Pool
}

// NewStore returns a Store over db.
func NewStore(db *pgxpool.Pool) *Store { return &Store{db: db} }

// CarregarSujeito reads the user's role and links. It runs on every request, so a
// removed link or a changed role takes effect on the next one. An unknown user
// gives ErrNegado.
func (s *Store) CarregarSujeito(ctx context.Context, usuarioID int64) (Sujeito, error) {
	var papel string
	var turmas, disciplinas []int64
	// One statement, so role and links come from the same snapshot.
	err := s.db.QueryRow(ctx,
		`SELECT u.papel,
		        coalesce(array_agg(v.turma_id ORDER BY v.id) FILTER (WHERE v.id IS NOT NULL), '{}'),
		        coalesce(array_agg(v.disciplina_id ORDER BY v.id) FILTER (WHERE v.id IS NOT NULL), '{}')
		 FROM usuarios u
		 LEFT JOIN vinculos v ON v.professor_id = u.id
		 WHERE u.id = $1
		 GROUP BY u.id`, usuarioID).Scan(&papel, &turmas, &disciplinas)
	if errors.Is(err, pgx.ErrNoRows) {
		return Sujeito{}, ErrNegado
	}
	if err != nil {
		return Sujeito{}, fmt.Errorf("authz: load subject: %w", err)
	}
	sj := Sujeito{UsuarioID: usuarioID, Papel: ParsePapel(papel)}
	for i := range turmas {
		sj.Vinculos = append(sj.Vinculos, Vinculo{TurmaID: turmas[i], DisciplinaID: disciplinas[i]})
	}
	return sj, nil
}

// DefinirPapel sets the role of the user named usuario. It is used only from the
// server command line to bootstrap the first Administrator.
func (s *Store) DefinirPapel(ctx context.Context, usuario string, p Papel) error {
	if _, ok := nomesPapel[p]; !ok {
		return ErrPapelInvalido
	}
	tag, err := s.db.Exec(ctx, `UPDATE usuarios SET papel = $2 WHERE usuario = $1`,
		strings.ToLower(strings.TrimSpace(usuario)), p.String())
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "23503" {
		return ErrPossuiVinculos
	}
	if err != nil {
		return fmt.Errorf("authz: set role: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrUsuarioNaoEncontrado
	}
	return nil
}
