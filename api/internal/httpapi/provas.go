package httpapi

import (
	"errors"
	"log/slog"
	"math"
	"mime"
	"net/http"
	"strconv"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
)

// provasHandlers serve exams, graded activities and guided studies (A6). Every
// route uses the Prova resource: only the professor with the exact class +
// subject link reaches them; the Administrator never does (regra 2).
type provasHandlers struct {
	logger *slog.Logger
	svc    *provas.Service
}

func (h provasHandlers) register(rt *router) {
	porProva := alvoDaProva(h.svc)
	rt.handle("GET /turmas/{turma}/disciplinas/{disciplina}/provas",
		exige(authz.Ler, authz.Prova, alvoDoCaminho), http.HandlerFunc(h.listar))
	rt.handle("POST /turmas/{turma}/disciplinas/{disciplina}/provas",
		exige(authz.Escrever, authz.Prova, alvoDoCaminho), http.HandlerFunc(h.criar))
	rt.handle("GET /provas/{prova}", exige(authz.Ler, authz.Prova, porProva), http.HandlerFunc(h.obter))
	rt.handle("PUT /provas/{prova}", exige(authz.Escrever, authz.Prova, porProva), http.HandlerFunc(h.editar))
	rt.handle("POST /provas/{prova}/confirmar", exige(authz.Escrever, authz.Prova, porProva), http.HandlerFunc(h.confirmar))
	rt.handle("POST /provas/{prova}/copiar", exige(authz.Escrever, authz.Prova, porProva), http.HandlerFunc(h.copiar))
}

// questaoJSON is both the input of the edit and the output. alternativas is []
// on a discursive question; gabarito and criterio are null when they do not apply.
type questaoJSON struct {
	Tipo         provas.TipoQuestao `json:"tipo"`
	Enunciado    string             `json:"enunciado"`
	Alternativas []string           `json:"alternativas"`
	Gabarito     *int               `json:"gabarito"`
	Criterio     *string            `json:"criterio"`
	Pontos       float64            `json:"pontos"`
}

// provaJSON is closed: no QR token, no author, no job and no material keys.
type provaJSON struct {
	ID             int64              `json:"id"`
	TurmaID        int64              `json:"turma_id"`
	DisciplinaID   int64              `json:"disciplina_id"`
	Tipo           provas.Tipo        `json:"tipo"`
	Titulo         string             `json:"titulo"`
	Status         provas.Status      `json:"status"`
	Geracao        provas.Geracao     `json:"geracao"`
	Parametros     *provas.Parametros `json:"parametros"`
	CopiadaDe      *int64             `json:"copiada_de"`
	IAModelo       *string            `json:"ia_modelo"`
	IAVersaoPrompt *string            `json:"ia_versao_prompt"`
	CriadoEm       time.Time          `json:"criado_em"`
	AtualizadoEm   time.Time          `json:"atualizado_em"`
	ConfirmadaEm   *time.Time         `json:"confirmada_em"`
	Questoes       []questaoJSON      `json:"questoes"`
}

// provaResumoJSON is the list item: no questions.
type provaResumoJSON struct {
	ID            int64          `json:"id"`
	TurmaID       int64          `json:"turma_id"`
	DisciplinaID  int64          `json:"disciplina_id"`
	Tipo          provas.Tipo    `json:"tipo"`
	Titulo        string         `json:"titulo"`
	Status        provas.Status  `json:"status"`
	Geracao       provas.Geracao `json:"geracao"`
	CopiadaDe     *int64         `json:"copiada_de"`
	TotalQuestoes int            `json:"total_questoes"`
	CriadoEm      time.Time      `json:"criado_em"`
	AtualizadoEm  time.Time      `json:"atualizado_em"`
	ConfirmadaEm  *time.Time     `json:"confirmada_em"`
}

func opcional(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

func utc(t *time.Time) *time.Time {
	if t == nil {
		return nil
	}
	u := t.UTC()
	return &u
}

func questaoDe(q provas.Questao) questaoJSON {
	j := questaoJSON{Tipo: q.Tipo, Enunciado: q.Enunciado, Alternativas: q.Alternativas, Gabarito: q.Gabarito, Pontos: q.Pontos}
	if j.Alternativas == nil {
		j.Alternativas = []string{}
	}
	if q.Tipo == provas.Discursiva {
		j.Criterio = &q.Criterio
	}
	return j
}

func questaoDeJSON(j questaoJSON) provas.Questao {
	q := provas.Questao{Tipo: j.Tipo, Enunciado: j.Enunciado, Alternativas: j.Alternativas, Gabarito: j.Gabarito, Pontos: j.Pontos}
	if j.Criterio != nil {
		q.Criterio = *j.Criterio
	}
	return q
}

func provaDe(p provas.Prova) provaJSON {
	return provaJSON{ID: p.ID, TurmaID: p.TurmaID, DisciplinaID: p.DisciplinaID, Tipo: p.Tipo, Titulo: p.Titulo,
		Status: p.Status, Geracao: p.Geracao, Parametros: p.Parametros, CopiadaDe: p.CopiadaDe,
		IAModelo: opcional(p.IAModelo), IAVersaoPrompt: opcional(p.IAVersaoPrompt),
		CriadoEm: p.CriadoEm.UTC(), AtualizadoEm: p.AtualizadoEm.UTC(), ConfirmadaEm: utc(p.ConfirmadaEm),
		Questoes: mapear(p.Questoes, questaoDe)}
}

func provaResumoDe(p provas.Prova) provaResumoJSON {
	return provaResumoJSON{ID: p.ID, TurmaID: p.TurmaID, DisciplinaID: p.DisciplinaID, Tipo: p.Tipo, Titulo: p.Titulo,
		Status: p.Status, Geracao: p.Geracao, CopiadaDe: p.CopiadaDe, TotalQuestoes: p.TotalQuestoes,
		CriadoEm: p.CriadoEm.UTC(), AtualizadoEm: p.AtualizadoEm.UTC(), ConfirmadaEm: utc(p.ConfirmadaEm)}
}

func (h provasHandlers) listar(w http.ResponseWriter, r *http.Request) {
	ps, err := h.svc.Listar(r.Context(), pathID(r, "turma"), pathID(r, "disciplina"))
	if err != nil {
		h.erro(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"provas": mapear(ps, provaResumoDe)})
}

func (h provasHandlers) criar(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Tipo       provas.Tipo       `json:"tipo"`
		Titulo     string            `json:"titulo"`
		Materiais  []int64           `json:"materiais"`
		Parametros provas.Parametros `json:"parametros"`
	}
	if !decodeJSONMax(w, r, &in, maxAuthBody) {
		return
	}
	sj, ok := SujeitoFrom(r.Context())
	if !ok {
		h.erro(w, r, errors.New("subject missing from context"))
		return
	}
	p, err := h.svc.Criar(r.Context(), provas.NovaProva{
		TurmaID: pathID(r, "turma"), DisciplinaID: pathID(r, "disciplina"), CriadoPor: sj.UsuarioID,
		Tipo: in.Tipo, Titulo: in.Titulo, Materiais: in.Materiais, Parametros: in.Parametros,
	})
	if err != nil {
		h.erro(w, r, err)
		return
	}
	h.auditar(r, "rascunho de prova pedido", sj.UsuarioID, p.ID)
	writeJSON(w, http.StatusCreated, provaDe(p))
}

func (h provasHandlers) obter(w http.ResponseWriter, r *http.Request) {
	p, err := h.svc.Obter(r.Context(), pathID(r, "prova"))
	if err != nil {
		h.erro(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, provaDe(p))
}

func (h provasHandlers) editar(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Titulo   string        `json:"titulo"`
		Questoes []questaoJSON `json:"questoes"`
	}
	if !decodeJSONMax(w, r, &in, h.svc.MaxCorpo()) {
		return
	}
	p, err := h.svc.Editar(r.Context(), pathID(r, "prova"), provas.Edicao{
		Titulo: in.Titulo, Questoes: mapear(in.Questoes, questaoDeJSON),
	})
	if err != nil {
		h.erro(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, provaDe(p))
}

func (h provasHandlers) confirmar(w http.ResponseWriter, r *http.Request) {
	// atualizado_em is the version the professor reviewed, exactly as read.
	var in struct {
		AtualizadoEm *time.Time `json:"atualizado_em"`
	}
	if !decodeJSONMax(w, r, &in, maxAuthBody) {
		return
	}
	if in.AtualizadoEm == nil {
		writeError(w, http.StatusBadRequest, "dados_invalidos")
		return
	}
	p, err := h.svc.Confirmar(r.Context(), pathID(r, "prova"), *in.AtualizadoEm)
	if err != nil {
		h.erro(w, r, err)
		return
	}
	if sj, ok := SujeitoFrom(r.Context()); ok {
		h.auditar(r, "prova confirmada", sj.UsuarioID, p.ID)
	}
	writeJSON(w, http.StatusOK, provaDe(p))
}

func (h provasHandlers) copiar(w http.ResponseWriter, r *http.Request) {
	if !exigeJSON(w, r) {
		return
	}
	sj, ok := SujeitoFrom(r.Context())
	if !ok {
		h.erro(w, r, errors.New("subject missing from context"))
		return
	}
	p, err := h.svc.Copiar(r.Context(), pathID(r, "prova"), sj.UsuarioID)
	if err != nil {
		h.erro(w, r, err)
		return
	}
	h.auditar(r, "prova copiada", sj.UsuarioID, p.ID, slog.Int64("copiada_de", pathID(r, "prova")))
	writeJSON(w, http.StatusCreated, provaDe(p))
}

// exigeJSON is the CSRF check of the POST routes without a body (/copiar): like the JSON
// routes, they require Content-Type application/json, which a cross-site form
// cannot send. The body, if any, is ignored.
func exigeJSON(w http.ResponseWriter, r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mt != "application/json" {
		writeError(w, http.StatusUnsupportedMediaType, "requisicao_invalida")
		return false
	}
	return true
}

// auditar logs ids only: never the exam content.
func (h provasHandlers) auditar(r *http.Request, msg string, usuario, prova int64, attrs ...slog.Attr) {
	attrs = append([]slog.Attr{
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.Int64("usuario_id", usuario),
		slog.Int64("prova_id", prova),
	}, attrs...)
	h.logger.LogAttrs(r.Context(), slog.LevelInfo, msg, attrs...)
}

// erro maps domain errors to their codes; anything else is logged and answered
// with the generic erro_interno.
func (h provasHandlers) erro(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, provas.ErrDadosInvalidos):
		writeError(w, http.StatusBadRequest, "dados_invalidos")
	case errors.Is(err, provas.ErrConfirmada):
		writeError(w, http.StatusConflict, "prova_confirmada")
	case errors.Is(err, provas.ErrEmGeracao):
		writeError(w, http.StatusConflict, "rascunho_em_geracao")
	case errors.Is(err, provas.ErrLimiteRascunhos):
		espera := time.Hour
		var lim *provas.LimiteError
		if errors.As(err, &lim) {
			espera = lim.Espera
		}
		w.Header().Set("Retry-After", strconv.Itoa(int(math.Ceil(espera.Seconds()))))
		writeError(w, http.StatusTooManyRequests, "limite_rascunhos")
	case errors.Is(err, provas.ErrVersaoDesatualizada):
		writeError(w, http.StatusConflict, "versao_desatualizada")
	case errors.Is(err, provas.ErrSemQuestoes):
		writeError(w, http.StatusUnprocessableEntity, "prova_sem_questoes")
	case errors.Is(err, provas.ErrNaoEncontrado):
		// Exams are never deleted; same answer as the policy for a missing id.
		writeError(w, http.StatusForbidden, "acesso_negado")
	default:
		h.logger.LogAttrs(r.Context(), slog.LevelError, "provas request failed",
			slog.String("request_id", requestIDFrom(r.Context())),
			slog.String("path", r.URL.Path),
			slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "erro_interno")
	}
}
