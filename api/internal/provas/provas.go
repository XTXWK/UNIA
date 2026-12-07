// Package provas holds exams, graded activities and guided studies (RF03): an AI
// draft requested from the class materials, edited by the professor, confirmed
// (then immutable) and copied to edit again with a new QR token.
//
// It knows nothing about HTTP or authorization: httpapi runs the policy (resource
// Prova, exact class + subject link) before calling anything here, and Alvo gives
// the policy the class and subject of an exam id.
package provas

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Errors returned to callers. Their messages are safe to show to a client.
var (
	ErrDadosInvalidos = errors.New("provas: dados inválidos")
	ErrNaoEncontrado  = errors.New("provas: prova não encontrada")
	ErrConfirmada     = errors.New("provas: prova confirmada não muda")
	ErrEmGeracao      = errors.New("provas: rascunho ainda em geração")
	ErrSemQuestoes    = errors.New("provas: prova sem questões")
	// ErrVersaoDesatualizada: the exam changed after the client read it.
	ErrVersaoDesatualizada = errors.New("provas: versão da prova desatualizada")
	// ErrLimiteRascunhos: the professor asked for too many AI drafts in the last
	// hour. The error is a *LimiteError, which says how long to wait.
	ErrLimiteRascunhos = errors.New("provas: limite de rascunhos por hora atingido")
)

// LimiteError is ErrLimiteRascunhos with the wait until the next free slot.
type LimiteError struct {
	Espera time.Duration
}

func (e *LimiteError) Error() string { return ErrLimiteRascunhos.Error() }

// Is makes errors.Is(err, ErrLimiteRascunhos) true.
func (e *LimiteError) Is(target error) bool { return target == ErrLimiteRascunhos }

// PadraoRascunhosPorHora is the AI draft limit per professor when Config leaves it 0.
const PadraoRascunhosPorHora = 10

// limiteLockClass namespaces the advisory lock of the draft limit (two-key form;
// auth uses 7_202_602 and the migrations the single-key form).
const limiteLockClass = 7_202_606

// esperaLock caps the wait for the draft limit lock.
const esperaLock = 2 * time.Second

// Tipo is the kind of assessment; all follow the same flow.
type Tipo string

// Kinds of assessment.
const (
	TipoProva          Tipo = "prova"
	TipoAtividade      Tipo = "atividade"
	TipoEstudoDirigido Tipo = "estudo_dirigido"
)

// TipoQuestao is the format of a question.
type TipoQuestao string

// Question formats.
const (
	Objetiva   TipoQuestao = "objetiva"
	Discursiva TipoQuestao = "discursiva"
)

// Status is the life-cycle state of an exam.
type Status string

// States.
const (
	Rascunho   Status = "rascunho"
	Confirmada Status = "confirmada"
)

// Geracao is the state of the AI draft.
type Geracao string

// Draft states.
const (
	GeracaoPendente  Geracao = "pendente"
	GeracaoConcluida Geracao = "concluida"
	GeracaoFalhou    Geracao = "falhou"
	GeracaoSemIA     Geracao = "sem_ia"
)

// Config are the ceilings of the service. Types and amounts come with each
// request; these only bound them.
type Config struct {
	MaxQuestoes     int
	MaxAlternativas int
	MaxPontos       float64
	// MaxRascunhosPorHora is how many AI drafts one professor may ask for in any
	// sliding hour; 0 means PadraoRascunhosPorHora. Copies do not count.
	MaxRascunhosPorHora int
	// Logger receives why a worker result was refused; nil discards.
	Logger *slog.Logger
}

// GrupoQuestoes asks for Quantidade questions of one format.
type GrupoQuestoes struct {
	Tipo         TipoQuestao `json:"tipo"`
	Quantidade   int         `json:"quantidade"`
	Alternativas int         `json:"alternativas,omitempty"`
	Pontos       float64     `json:"pontos"`
}

// Parametros is what the professor asks of the AI draft.
type Parametros struct {
	Questoes []GrupoQuestoes `json:"questoes"`
}

// NovaProva is a request for an AI draft.
type NovaProva struct {
	TurmaID, DisciplinaID, CriadoPor int64
	Tipo                             Tipo
	Titulo                           string
	Materiais                        []int64
	Parametros                       Parametros
}

// Questao is one question. Gabarito (objetiva) is the 0-based index of the right
// alternative; Criterio (discursiva) is the grading criterion.
type Questao struct {
	Tipo         TipoQuestao
	Enunciado    string
	Alternativas []string
	Gabarito     *int
	Criterio     string
	Pontos       float64
}

// Edicao replaces the title and the whole list of questions of a draft.
type Edicao struct {
	Titulo   string
	Questoes []Questao
}

// Prova is an exam. The QR token, the author and the job stay out of this type
// on purpose: it goes to the client.
type Prova struct {
	ID, TurmaID, DisciplinaID int64
	Tipo                      Tipo
	Titulo                    string
	Status                    Status
	Geracao                   Geracao
	// Parametros is nil for a copy (no AI request).
	Parametros     *Parametros
	CopiadaDe      *int64
	IAModelo       string
	IAVersaoPrompt string
	CriadoEm       time.Time
	AtualizadoEm   time.Time
	ConfirmadaEm   *time.Time
	// Questoes is filled by Obter and the writes; Listar leaves it nil.
	Questoes      []Questao
	TotalQuestoes int
}

// Service stores exams in Postgres.
type Service struct {
	db     *pgxpool.Pool
	cfg    Config
	logger *slog.Logger
}

// New returns a Service.
func New(db *pgxpool.Pool, cfg Config) *Service {
	l := cfg.Logger
	if l == nil {
		l = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if cfg.MaxRascunhosPorHora <= 0 {
		cfg.MaxRascunhosPorHora = PadraoRascunhosPorHora
	}
	return &Service{db: db, cfg: cfg, logger: l}
}

// tetoCorpo is the absolute ceiling of an edit body, whatever the Config.
const tetoCorpo = 4 << 20

// MaxCorpo is the largest JSON body worth reading for an exam: room for
// MaxQuestoes full questions, never more than 4 MiB.
func (s *Service) MaxCorpo() int64 { return min(int64(s.cfg.MaxQuestoes+1)*(64<<10), tetoCorpo) }

// Criar validates the request and records, in one transaction, the draft, the
// materials it uses and its draft_exam job (the worker picks the job up). Every
// material must belong to the same class + subject; any other id, existing or
// not, is ErrDadosInvalidos.
func (s *Service) Criar(ctx context.Context, n NovaProva) (Prova, error) {
	titulo, ok := texto(n.Titulo, maxTitulo, false)
	if !ok || !validarTipo(n.Tipo) || n.TurmaID <= 0 || n.DisciplinaID <= 0 || n.CriadoPor <= 0 {
		return Prova{}, ErrDadosInvalidos
	}
	if err := s.cfg.validarParametros(n.Parametros); err != nil {
		return Prova{}, err
	}
	if len(n.Materiais) == 0 || len(n.Materiais) > maxMateriais {
		return Prova{}, ErrDadosInvalidos
	}
	vistos := make(map[int64]bool, len(n.Materiais))
	for _, m := range n.Materiais {
		if m <= 0 || vistos[m] {
			return Prova{}, ErrDadosInvalidos
		}
		vistos[m] = true
	}
	token, err := novoToken()
	if err != nil {
		return Prova{}, err
	}
	parametros, err := json.Marshal(n.Parametros)
	if err != nil {
		return Prova{}, fmt.Errorf("provas: encode parameters: %w", err)
	}
	var id int64
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := s.checarLimite(ctx, tx, n.CriadoPor); err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`SELECT id, chave_objeto, tipo FROM materiais
			 WHERE id = ANY($1) AND turma_id = $2 AND disciplina_id = $3
			 ORDER BY array_position($1, id)`, n.Materiais, n.TurmaID, n.DisciplinaID)
		if err != nil {
			return fmt.Errorf("provas: read materials: %w", err)
		}
		mats, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (MaterialJob, error) {
			var m MaterialJob
			return m, r.Scan(&m.ID, &m.Chave, &m.Tipo)
		})
		if err != nil {
			return fmt.Errorf("provas: read materials: %w", err)
		}
		if len(mats) != len(n.Materiais) {
			return ErrDadosInvalidos
		}
		payload, err := json.Marshal(PayloadDraftExam{Tipo: n.Tipo, Materiais: mats, Parametros: n.Parametros})
		if err != nil {
			return fmt.Errorf("provas: encode payload: %w", err)
		}
		var jobID int64
		if err := tx.QueryRow(ctx, `INSERT INTO jobs (tipo, payload) VALUES ($1, $2::jsonb) RETURNING id`,
			TipoJobDraftExam, string(payload)).Scan(&jobID); err != nil {
			return fmt.Errorf("provas: enqueue draft_exam: %w", err)
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO provas (turma_id, disciplina_id, criado_por, tipo, titulo, geracao, parametros, qr_token, rascunho_job_id)
			 VALUES ($1, $2, $3, $4, $5, 'pendente', $6::jsonb, $7, $8) RETURNING id`,
			n.TurmaID, n.DisciplinaID, n.CriadoPor, string(n.Tipo), titulo, string(parametros), token, jobID).Scan(&id); err != nil {
			return fmt.Errorf("provas: create: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO prova_materiais (prova_id, material_id, turma_id) SELECT $1, unnest($2::bigint[]), $3`,
			id, n.Materiais, n.TurmaID); err != nil {
			return fmt.Errorf("provas: link materials: %w", err)
		}
		return nil
	})
	if err != nil {
		return Prova{}, err
	}
	return s.Obter(ctx, id)
}

// checarLimite refuses the request when the professor already asked for
// MaxRascunhosPorHora AI drafts in the last hour (sliding window over the drafts
// with a job; copies have none). A per-professor advisory lock, held until the
// transaction ends, serializes concurrent requests: they cannot all count the same
// free slot. The wait is until the oldest request that fills the window leaves it.
// Waiting for the lock is capped (esperaLock): a burst of requests from one
// professor gets 429 instead of holding pool connections.
func (s *Service) checarLimite(ctx context.Context, tx pgx.Tx, professor int64) error {
	if _, err := tx.Exec(ctx, `SELECT set_config('lock_timeout', $1, true)`, esperaLock.String()); err != nil {
		return fmt.Errorf("provas: set lock timeout: %w", err)
	}
	// In a savepoint, so a timeout leaves the transaction usable for the reset.
	err := pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		_, err := sp.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2::bigint::text))`, limiteLockClass, professor)
		return err
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr.Code == "55P03" { // lock_not_available
		return &LimiteError{Espera: esperaLock}
	}
	if err != nil {
		return fmt.Errorf("provas: lock draft limit: %w", err)
	}
	if _, err := tx.Exec(ctx, `SET LOCAL lock_timeout TO DEFAULT`); err != nil {
		return fmt.Errorf("provas: reset lock timeout: %w", err)
	}
	var espera float64
	err = tx.QueryRow(ctx,
		`SELECT extract(epoch FROM criado_em + interval '1 hour' - clock_timestamp())::float8
		 FROM provas
		 WHERE criado_por = $1 AND rascunho_job_id IS NOT NULL AND criado_em > clock_timestamp() - interval '1 hour'
		 ORDER BY criado_em DESC OFFSET $2 - 1 LIMIT 1`, professor, s.cfg.MaxRascunhosPorHora).Scan(&espera)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("provas: count drafts: %w", err)
	}
	return &LimiteError{Espera: time.Duration(max(espera, 1) * float64(time.Second))}
}

// sincronizar locks the exam and, if its draft job finished since the last look,
// brings the result in: a valid result becomes the draft's questions (with the
// model and prompt version); an invalid result or a failed job marks the draft
// as failed, with nothing stored. Locking the row makes it run once per result.
func (s *Service) sincronizar(ctx context.Context, tx pgx.Tx, id int64) error {
	var geracao string
	var jobStatus *string
	var result []byte
	err := tx.QueryRow(ctx,
		`SELECT p.geracao, j.status, j.result
		 FROM provas p LEFT JOIN jobs j ON j.id = p.rascunho_job_id
		 WHERE p.id = $1 FOR UPDATE OF p`, id).Scan(&geracao, &jobStatus, &result)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNaoEncontrado
	}
	if err != nil {
		return fmt.Errorf("provas: lock: %w", err)
	}
	if Geracao(geracao) != GeracaoPendente || jobStatus == nil {
		return nil
	}
	switch *jobStatus {
	case "failed":
		return s.marcarFalha(ctx, tx, id)
	case "done":
	default:
		return nil
	}
	r, qs, err := s.cfg.lerResultado(result)
	if err != nil {
		s.logger.LogAttrs(ctx, slog.LevelWarn, "resultado do draft_exam recusado",
			slog.Int64("prova_id", id), slog.String("motivo", err.Error()))
		return s.marcarFalha(ctx, tx, id)
	}
	// In a savepoint: if the database still refuses the result (a CHECK the Go
	// validation missed), the draft is marked failed instead of failing every read.
	err = pgx.BeginFunc(ctx, tx, func(sp pgx.Tx) error {
		if err := inserirQuestoes(ctx, sp, id, qs); err != nil {
			return err
		}
		if _, err := sp.Exec(ctx,
			`UPDATE provas SET geracao = 'concluida', ia_modelo = $2, ia_versao_prompt = $3, atualizado_em = now()
			 WHERE id = $1`, id, r.Modelo, r.VersaoPrompt); err != nil {
			return fmt.Errorf("provas: import draft: %w", err)
		}
		return nil
	})
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && strings.HasPrefix(pgErr.Code, "23") {
		s.logger.LogAttrs(ctx, slog.LevelWarn, "resultado do draft_exam recusado pelo banco",
			slog.Int64("prova_id", id), slog.String("constraint", pgErr.ConstraintName))
		return s.marcarFalha(ctx, tx, id)
	}
	return err
}

func (s *Service) marcarFalha(ctx context.Context, tx pgx.Tx, id int64) error {
	if _, err := tx.Exec(ctx, `UPDATE provas SET geracao = 'falhou', atualizado_em = now() WHERE id = $1`, id); err != nil {
		return fmt.Errorf("provas: mark draft failed: %w", err)
	}
	return nil
}

func inserirQuestoes(ctx context.Context, tx pgx.Tx, provaID int64, qs []Questao) error {
	for i, q := range qs {
		alternativas := q.Alternativas
		if alternativas == nil {
			alternativas = []string{}
		}
		var criterio *string
		if q.Tipo == Discursiva {
			criterio = &q.Criterio
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO prova_questoes (prova_id, ordem, tipo, enunciado, alternativas, gabarito, criterio, pontos)
			 VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			provaID, i+1, string(q.Tipo), q.Enunciado, alternativas, q.Gabarito, criterio, q.Pontos); err != nil {
			return fmt.Errorf("provas: insert question: %w", err)
		}
	}
	return nil
}

// naProva runs fn in a transaction, after locking the exam and bringing in a
// finished draft. A missing exam is ErrNaoEncontrado.
func (s *Service) naProva(ctx context.Context, id int64, fn func(pgx.Tx) error) (Prova, error) {
	var p Prova
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if err := s.sincronizar(ctx, tx, id); err != nil {
			return err
		}
		if fn != nil {
			if err := fn(tx); err != nil {
				return err
			}
		}
		var err error
		p, err = ler(ctx, tx, id)
		return err
	})
	if err != nil {
		return Prova{}, err
	}
	return p, nil
}

const selectProva = `
	SELECT p.id, p.turma_id, p.disciplina_id, p.tipo, p.titulo, p.status, p.geracao, p.parametros,
	       p.copiada_de, coalesce(p.ia_modelo, ''), coalesce(p.ia_versao_prompt, ''),
	       p.criado_em, p.atualizado_em, p.confirmada_em,
	       (SELECT count(*) FROM prova_questoes q WHERE q.prova_id = p.id)
	FROM provas p`

func scanProva(r pgx.Row) (Prova, error) {
	var p Prova
	var parametros []byte
	err := r.Scan(&p.ID, &p.TurmaID, &p.DisciplinaID, &p.Tipo, &p.Titulo, &p.Status, &p.Geracao, &parametros,
		&p.CopiadaDe, &p.IAModelo, &p.IAVersaoPrompt, &p.CriadoEm, &p.AtualizadoEm, &p.ConfirmadaEm, &p.TotalQuestoes)
	if err != nil {
		return Prova{}, err
	}
	if parametros != nil {
		p.Parametros = &Parametros{}
		if err := json.Unmarshal(parametros, p.Parametros); err != nil {
			return Prova{}, fmt.Errorf("decode parameters: %w", err)
		}
	}
	return p, nil
}

func ler(ctx context.Context, tx pgx.Tx, id int64) (Prova, error) {
	p, err := scanProva(tx.QueryRow(ctx, selectProva+` WHERE p.id = $1`, id))
	if errors.Is(err, pgx.ErrNoRows) {
		return Prova{}, ErrNaoEncontrado
	}
	if err != nil {
		return Prova{}, fmt.Errorf("provas: read: %w", err)
	}
	rows, err := tx.Query(ctx,
		`SELECT tipo, enunciado, alternativas, gabarito, criterio, pontos::float8
		 FROM prova_questoes WHERE prova_id = $1 ORDER BY ordem`, id)
	if err != nil {
		return Prova{}, fmt.Errorf("provas: read questions: %w", err)
	}
	p.Questoes, err = pgx.CollectRows(rows, func(r pgx.CollectableRow) (Questao, error) {
		var q Questao
		var criterio *string
		if err := r.Scan(&q.Tipo, &q.Enunciado, &q.Alternativas, &q.Gabarito, &criterio, &q.Pontos); err != nil {
			return Questao{}, err
		}
		if len(q.Alternativas) == 0 {
			q.Alternativas = nil
		}
		if criterio != nil {
			q.Criterio = *criterio
		}
		return q, nil
	})
	if err != nil {
		return Prova{}, fmt.Errorf("provas: read questions: %w", err)
	}
	if p.Questoes == nil {
		p.Questoes = []Questao{}
	}
	return p, nil
}

// Listar returns the exams of a class + subject, newest first, without their
// questions. Drafts whose job finished are brought in first.
func (s *Service) Listar(ctx context.Context, turmaID, disciplinaID int64) ([]Prova, error) {
	rows, err := s.db.Query(ctx,
		`SELECT p.id FROM provas p JOIN jobs j ON j.id = p.rascunho_job_id
		 WHERE p.turma_id = $1 AND p.disciplina_id = $2 AND p.geracao = 'pendente' AND j.status IN ('done', 'failed')`,
		turmaID, disciplinaID)
	if err != nil {
		return nil, fmt.Errorf("provas: list finished drafts: %w", err)
	}
	prontas, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("provas: list finished drafts: %w", err)
	}
	for _, id := range prontas {
		// One broken draft must not take the whole list down: it shows as pendente.
		if err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error { return s.sincronizar(ctx, tx, id) }); err != nil {
			s.logger.LogAttrs(ctx, slog.LevelError, "importação do rascunho falhou na listagem",
				slog.Int64("prova_id", id), slog.String("error", err.Error()))
		}
	}
	rows, err = s.db.Query(ctx,
		selectProva+` WHERE p.turma_id = $1 AND p.disciplina_id = $2 ORDER BY p.criado_em DESC, p.id DESC`,
		turmaID, disciplinaID)
	if err != nil {
		return nil, fmt.Errorf("provas: list: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) (Prova, error) { return scanProva(r) })
	if err != nil {
		return nil, fmt.Errorf("provas: list: %w", err)
	}
	if out == nil {
		out = []Prova{}
	}
	return out, nil
}

// Obter returns an exam with its questions, bringing in a finished draft.
func (s *Service) Obter(ctx context.Context, id int64) (Prova, error) {
	return s.naProva(ctx, id, nil)
}

// estado reads the state of the exam already locked by sincronizar.
func estado(ctx context.Context, tx pgx.Tx, id int64) (Status, Geracao, error) {
	var st Status
	var g Geracao
	if err := tx.QueryRow(ctx, `SELECT status, geracao FROM provas WHERE id = $1`, id).Scan(&st, &g); err != nil {
		return "", "", fmt.Errorf("provas: read state: %w", err)
	}
	return st, g, nil
}

// editavel refuses a confirmed exam (regra 5) and a draft still being generated
// (the worker result must never overwrite the professor's edits).
func editavel(st Status, g Geracao) error {
	switch {
	case st == Confirmada:
		return ErrConfirmada
	case g == GeracaoPendente:
		return ErrEmGeracao
	}
	return nil
}

// Editar replaces the title and the whole list of questions of a draft.
func (s *Service) Editar(ctx context.Context, id int64, e Edicao) (Prova, error) {
	titulo, ok := texto(e.Titulo, maxTitulo, false)
	if !ok {
		return Prova{}, ErrDadosInvalidos
	}
	qs, err := s.cfg.validarQuestoes(e.Questoes)
	if err != nil {
		return Prova{}, err
	}
	return s.naProva(ctx, id, func(tx pgx.Tx) error {
		st, g, err := estado(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := editavel(st, g); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM prova_questoes WHERE prova_id = $1`, id); err != nil {
			return fmt.Errorf("provas: clear questions: %w", err)
		}
		if err := inserirQuestoes(ctx, tx, id, qs); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE provas SET titulo = $2, atualizado_em = now() WHERE id = $1`, id, titulo); err != nil {
			return fmt.Errorf("provas: update: %w", err)
		}
		return nil
	})
}

// Confirmar is the professor's explicit review: the exam becomes immutable. A
// draft still being generated or without questions is refused. versao is the
// AtualizadoEm the client read: if the exam changed since (an edit in another
// tab, or the worker result brought in), it is ErrVersaoDesatualizada and the
// client must read it again. The PDFs (regra 6) hook in here in A7.
func (s *Service) Confirmar(ctx context.Context, id int64, versao time.Time) (Prova, error) {
	return s.naProva(ctx, id, func(tx pgx.Tx) error {
		st, g, err := estado(ctx, tx, id)
		if err != nil {
			return err
		}
		if err := editavel(st, g); err != nil {
			return err
		}
		var atual time.Time
		if err := tx.QueryRow(ctx, `SELECT atualizado_em FROM provas WHERE id = $1`, id).Scan(&atual); err != nil {
			return fmt.Errorf("provas: read version: %w", err)
		}
		if !atual.Equal(versao) {
			return ErrVersaoDesatualizada
		}
		var n int
		if err := tx.QueryRow(ctx, `SELECT count(*) FROM prova_questoes WHERE prova_id = $1`, id).Scan(&n); err != nil {
			return fmt.Errorf("provas: count questions: %w", err)
		}
		if n == 0 {
			return ErrSemQuestoes
		}
		if _, err := tx.Exec(ctx,
			`UPDATE provas SET status = 'confirmada', confirmada_em = now(), atualizado_em = now() WHERE id = $1`, id); err != nil {
			return fmt.Errorf("provas: confirm: %w", err)
		}
		return nil
	})
}

// Copiar creates a new draft in the same class + subject, with the same kind,
// title and questions, a new QR token and no AI job. The original does not
// change. A draft still being generated is refused.
func (s *Service) Copiar(ctx context.Context, id, copiadoPor int64) (Prova, error) {
	if copiadoPor <= 0 {
		return Prova{}, ErrDadosInvalidos
	}
	token, err := novoToken()
	if err != nil {
		return Prova{}, err
	}
	var novo int64
	_, err = s.naProva(ctx, id, func(tx pgx.Tx) error {
		_, g, err := estado(ctx, tx, id)
		if err != nil {
			return err
		}
		if g == GeracaoPendente {
			return ErrEmGeracao
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO provas (turma_id, disciplina_id, criado_por, tipo, titulo, geracao, qr_token, copiada_de)
			 SELECT turma_id, disciplina_id, $2, tipo, titulo, 'sem_ia', $3, id FROM provas WHERE id = $1
			 RETURNING id`, id, copiadoPor, token).Scan(&novo); err != nil {
			return fmt.Errorf("provas: copy: %w", err)
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO prova_questoes (prova_id, ordem, tipo, enunciado, alternativas, gabarito, criterio, pontos)
			 SELECT $2, ordem, tipo, enunciado, alternativas, gabarito, criterio, pontos
			 FROM prova_questoes WHERE prova_id = $1`, id, novo); err != nil {
			return fmt.Errorf("provas: copy questions: %w", err)
		}
		return nil
	})
	if err != nil {
		return Prova{}, err
	}
	return s.Obter(ctx, novo)
}

// Alvo returns the class and subject of an exam, for the authorization policy.
// A missing exam is ErrNaoEncontrado.
func (s *Service) Alvo(ctx context.Context, id int64) (turmaID, disciplinaID int64, err error) {
	err = s.db.QueryRow(ctx, `SELECT turma_id, disciplina_id FROM provas WHERE id = $1`, id).Scan(&turmaID, &disciplinaID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, 0, ErrNaoEncontrado
	}
	if err != nil {
		return 0, 0, fmt.Errorf("provas: target: %w", err)
	}
	return turmaID, disciplinaID, nil
}

// novoToken returns a random QR token (128 bits), never derived from the exam.
func novoToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("provas: random token: %w", err)
	}
	return hex.EncodeToString(b), nil
}
