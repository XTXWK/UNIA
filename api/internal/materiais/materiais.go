// Package materiais holds the class materials (RF01) of a class + subject and the
// per-student delivery tracking (RF02). Files live in the object storage; the
// database keeps their metadata and a random object key.
//
// It knows nothing about HTTP or authorization: httpapi runs the policy (resource
// Material, exact class + subject link) before calling anything here, and Alvo
// gives the policy the class and subject of a material id.
package materiais

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/armazenamento"
)

// Errors returned to callers. Their messages are safe to show to a client.
var (
	ErrDadosInvalidos     = errors.New("materiais: dados inválidos")
	ErrTipoNaoPermitido   = errors.New("materiais: tipo de arquivo não permitido")
	ErrGrandeDemais       = errors.New("materiais: arquivo grande demais")
	ErrNaoEncontrado      = errors.New("materiais: material não encontrado")
	ErrAlunoNaoEncontrado = errors.New("materiais: aluno não encontrado na turma do material")
)

// Config are the limits of the service.
type Config struct {
	// MaxBytes is the largest file accepted.
	MaxBytes int64
	// ValidadeLink is how long a signed download link works.
	ValidadeLink time.Duration
}

// Material is one file of a class + subject, with its delivery count. The object
// key and the uploader stay out of this type on purpose: it goes to the client.
type Material struct {
	ID           int64
	TurmaID      int64
	DisciplinaID int64
	Titulo       string
	NomeArquivo  string
	Tipo         string
	Tamanho      int64
	CriadoEm     time.Time
	// Entregues is how many students of the class have it marked as delivered.
	Entregues int
	// TotalAlunos is how many students the class has now.
	TotalAlunos int
}

// NovoMaterial is an upload of Tamanho bytes. Conteudo is random-access (the
// multipart file is), so the ZIP structure of Office files can be checked.
type NovoMaterial struct {
	TurmaID, DisciplinaID, EnviadoPor int64
	Titulo, NomeArquivo               string
	Tamanho                           int64
	Conteudo                          io.ReaderAt
}

// Entrega is the delivery state of one student of the material's class.
type Entrega struct {
	AlunoID       int64
	Nome          string
	Identificador string
	// EntregueEm is nil while not delivered.
	EntregueEm *time.Time
}

// Link is a signed download link.
type Link struct {
	URL      string
	ExpiraEm time.Time
}

// Service stores materials in Postgres and in the object storage.
type Service struct {
	db  *pgxpool.Pool
	arm armazenamento.Armazenamento
	cfg Config
}

// New returns a Service.
func New(db *pgxpool.Pool, arm armazenamento.Armazenamento, cfg Config) *Service {
	return &Service{db: db, arm: arm, cfg: cfg}
}

// MaxBytes is the largest file accepted.
func (s *Service) MaxBytes() int64 { return s.cfg.MaxBytes }

// Criar validates the upload (title, name, size and type by extension and
// content), sends it to the storage under a random key and records it. If the
// record fails, the object is removed, so no file is left without its row.
func (s *Service) Criar(ctx context.Context, n NovoMaterial) (Material, error) {
	titulo, err := ValidarTitulo(n.Titulo)
	if err != nil {
		return Material{}, err
	}
	nome, err := NomeArquivo(n.NomeArquivo)
	if err != nil {
		return Material{}, err
	}
	if n.Tamanho <= 0 || n.Conteudo == nil {
		return Material{}, ErrDadosInvalidos
	}
	if n.Tamanho > s.cfg.MaxBytes {
		return Material{}, ErrGrandeDemais
	}
	amostra := make([]byte, min(n.Tamanho, TamanhoAmostra))
	var ultimo [1]byte
	// The declared size must match the content: the sample and the last byte exist.
	if _, err := n.Conteudo.ReadAt(amostra, 0); err != nil && !errors.Is(err, io.EOF) {
		return Material{}, ErrDadosInvalidos
	}
	if k, _ := n.Conteudo.ReadAt(ultimo[:], n.Tamanho-1); k != 1 {
		return Material{}, ErrDadosInvalidos
	}
	tipo, err := DetectarTipo(nome, amostra)
	if err != nil {
		return Material{}, err
	}
	if err := ValidarConteudo(tipo, n.Conteudo, n.Tamanho); err != nil {
		return Material{}, err
	}
	chave, err := novaChave()
	if err != nil {
		return Material{}, err
	}
	if err := s.arm.Enviar(ctx, chave, tipo, io.NewSectionReader(n.Conteudo, 0, n.Tamanho), n.Tamanho); err != nil {
		return Material{}, fmt.Errorf("materiais: store object: %w", err)
	}
	var id int64
	err = s.db.QueryRow(ctx,
		`INSERT INTO materiais (turma_id, disciplina_id, enviado_por, titulo, nome_arquivo, tipo, tamanho, chave_objeto)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		n.TurmaID, n.DisciplinaID, n.EnviadoPor, titulo, nome, tipo, n.Tamanho, chave).Scan(&id)
	if err != nil {
		// The request may be gone; the cleanup still runs.
		if rmErr := s.arm.Remover(context.WithoutCancel(ctx), chave); rmErr != nil {
			err = errors.Join(err, fmt.Errorf("remove orphan object: %w", rmErr))
		}
		return Material{}, fmt.Errorf("materiais: create: %w", err)
	}
	return s.obter(ctx, id)
}

const selectMaterial = `
	SELECT m.id, m.turma_id, m.disciplina_id, m.titulo, m.nome_arquivo, m.tipo, m.tamanho, m.criado_em,
	       (SELECT count(*) FROM material_entregas e WHERE e.material_id = m.id),
	       (SELECT count(*) FROM alunos a WHERE a.turma_id = m.turma_id)
	FROM materiais m`

func scanMaterial(r pgx.Row) (Material, error) {
	var m Material
	err := r.Scan(&m.ID, &m.TurmaID, &m.DisciplinaID, &m.Titulo, &m.NomeArquivo, &m.Tipo, &m.Tamanho, &m.CriadoEm,
		&m.Entregues, &m.TotalAlunos)
	return m, err
}

func (s *Service) obter(ctx context.Context, id int64) (Material, error) {
	m, err := scanMaterial(s.db.QueryRow(ctx, selectMaterial+` WHERE m.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Material{}, ErrNaoEncontrado
	}
	if err != nil {
		return Material{}, fmt.Errorf("materiais: read: %w", err)
	}
	return m, nil
}

// Listar returns the materials of a class + subject, newest first.
func (s *Service) Listar(ctx context.Context, turmaID, disciplinaID int64) ([]Material, error) {
	rows, err := s.db.Query(ctx,
		selectMaterial+` WHERE m.turma_id = $1 AND m.disciplina_id = $2 ORDER BY m.criado_em DESC, m.id DESC`,
		turmaID, disciplinaID)
	if err != nil {
		return nil, fmt.Errorf("materiais: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Material, error) { return scanMaterial(r) })
	if err != nil {
		return nil, fmt.Errorf("materiais: list: %w", err)
	}
	if out == nil {
		out = []Material{}
	}
	return out, nil
}

// Alvo returns the class and subject of a material, for the authorization policy.
// A missing material is ErrNaoEncontrado.
func (s *Service) Alvo(ctx context.Context, id int64) (turmaID, disciplinaID int64, err error) {
	err = s.db.QueryRow(ctx, `SELECT turma_id, disciplina_id FROM materiais WHERE id = $1`, id).Scan(&turmaID, &disciplinaID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, ErrNaoEncontrado
	}
	if err != nil {
		return 0, 0, fmt.Errorf("materiais: target: %w", err)
	}
	return turmaID, disciplinaID, nil
}

// LinkDownload signs a download link valid for Config.ValidadeLink. Call it only
// after the policy allowed reading the material.
func (s *Service) LinkDownload(ctx context.Context, id int64) (Link, error) {
	var chave, nome, tipo string
	err := s.db.QueryRow(ctx, `SELECT chave_objeto, nome_arquivo, tipo FROM materiais WHERE id = $1`, id).
		Scan(&chave, &nome, &tipo)
	if errors.Is(err, pgx.ErrNoRows) {
		return Link{}, ErrNaoEncontrado
	}
	if err != nil {
		return Link{}, fmt.Errorf("materiais: read for download: %w", err)
	}
	// Taken before signing, so the link never outlives what the client is told.
	expira := time.Now().Add(s.cfg.ValidadeLink)
	url, err := s.arm.LinkDownload(ctx, chave, nome, tipo, s.cfg.ValidadeLink)
	if err != nil {
		return Link{}, fmt.Errorf("materiais: sign download: %w", err)
	}
	return Link{URL: url, ExpiraEm: expira}, nil
}

// ListarEntregas returns every student of the material's class, by identifier,
// with the delivery time or nil.
func (s *Service) ListarEntregas(ctx context.Context, materialID int64) ([]Entrega, error) {
	rows, err := s.db.Query(ctx,
		`SELECT a.id, a.nome, a.identificador, e.entregue_em
		 FROM materiais m
		 JOIN alunos a ON a.turma_id = m.turma_id
		 LEFT JOIN material_entregas e ON e.material_id = m.id AND e.aluno_id = a.id
		 WHERE m.id = $1
		 ORDER BY a.identificador, a.id`, materialID)
	if err != nil {
		return nil, fmt.Errorf("materiais: list deliveries: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Entrega, error) {
		var e Entrega
		return e, r.Scan(&e.AlunoID, &e.Nome, &e.Identificador, &e.EntregueEm)
	})
	if err != nil {
		return nil, fmt.Errorf("materiais: list deliveries: %w", err)
	}
	if out == nil {
		out = []Entrega{}
	}
	return out, nil
}

// alvoEntrega finds the material and the student only together, in the same class.
const alvoEntrega = `
	WITH alvo AS (
		SELECT m.id AS material_id, a.id AS aluno_id, m.turma_id
		FROM materiais m JOIN alunos a ON a.turma_id = m.turma_id
		WHERE m.id = $1 AND a.id = $2
	)`

// MarcarEntrega marks the material as delivered to the student. Marking again
// changes nothing. A student of another class is ErrAlunoNaoEncontrado.
func (s *Service) MarcarEntrega(ctx context.Context, materialID, alunoID int64) error {
	var n int
	err := s.db.QueryRow(ctx, alvoEntrega+`,
		ins AS (
			INSERT INTO material_entregas (material_id, aluno_id, turma_id)
			SELECT material_id, aluno_id, turma_id FROM alvo
			ON CONFLICT (material_id, aluno_id) DO NOTHING
		)
		SELECT count(*) FROM alvo`, materialID, alunoID).Scan(&n)
	return resultadoEntrega(n, err, "mark")
}

// DesmarcarEntrega clears the delivery. A student of another class is ErrAlunoNaoEncontrado.
func (s *Service) DesmarcarEntrega(ctx context.Context, materialID, alunoID int64) error {
	var n int
	err := s.db.QueryRow(ctx, alvoEntrega+`,
		del AS (
			DELETE FROM material_entregas e USING alvo
			WHERE e.material_id = alvo.material_id AND e.aluno_id = alvo.aluno_id
		)
		SELECT count(*) FROM alvo`, materialID, alunoID).Scan(&n)
	return resultadoEntrega(n, err, "unmark")
}

func resultadoEntrega(n int, err error, op string) error {
	var pgErr *pgconn.PgError
	switch {
	// 23503: the student was removed at the same moment.
	case errors.As(err, &pgErr) && pgErr.Code == "23503":
		return ErrAlunoNaoEncontrado
	case err != nil:
		return fmt.Errorf("materiais: %s delivery: %w", op, err)
	case n == 0:
		return ErrAlunoNaoEncontrado
	}
	return nil
}

// novaChave returns a random object key (128 bits), never derived from user input.
func novaChave() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("materiais: random key: %w", err)
	}
	return "materiais/" + hex.EncodeToString(b), nil
}
