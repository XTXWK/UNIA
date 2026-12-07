package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
)

// cadastroHandlers serve the Administrator's registry (A3b). Writes and lists go
// through cadastro(); reading one class, its students or one subject goes through
// the Turma and Disciplina rules, so a linked professor gets them too.
//
// The JSON types below are closed on purpose: Turma and Disciplina responses never
// carry exams, grades or sheet readings (premissa "Escopo largo de Turma e
// Disciplina" em docs/spec/perguntas-abertas.md).
type cadastroHandlers struct {
	logger *slog.Logger
	store  *cadastros.Store
}

func (h cadastroHandlers) register(rt *router) {
	rt.handle("GET /turmas", cadastro(authz.Ler), http.HandlerFunc(h.listarTurmas))
	rt.handle("POST /turmas", cadastro(authz.Escrever), http.HandlerFunc(h.criarTurma))
	rt.handle("GET /turmas/{turma}", exige(authz.Ler, authz.Turma, alvoDoCaminho), http.HandlerFunc(h.obterTurma))
	rt.handle("PUT /turmas/{turma}", cadastro(authz.Escrever), http.HandlerFunc(h.renomearTurma))
	rt.handle("DELETE /turmas/{turma}", cadastro(authz.Escrever), http.HandlerFunc(h.removerTurma))

	rt.handle("GET /turmas/{turma}/alunos", exige(authz.Ler, authz.Turma, alvoDoCaminho), http.HandlerFunc(h.listarAlunos))
	rt.handle("POST /turmas/{turma}/alunos", cadastro(authz.Escrever), http.HandlerFunc(h.criarAluno))
	rt.handle("PUT /turmas/{turma}/alunos/{aluno}", cadastro(authz.Escrever), http.HandlerFunc(h.alterarAluno))
	rt.handle("DELETE /turmas/{turma}/alunos/{aluno}", cadastro(authz.Escrever), http.HandlerFunc(h.removerAluno))

	rt.handle("GET /disciplinas", cadastro(authz.Ler), http.HandlerFunc(h.listarDisciplinas))
	rt.handle("POST /disciplinas", cadastro(authz.Escrever), http.HandlerFunc(h.criarDisciplina))
	rt.handle("GET /disciplinas/{disciplina}", exige(authz.Ler, authz.Disciplina, alvoDoCaminho), http.HandlerFunc(h.obterDisciplina))
	rt.handle("PUT /disciplinas/{disciplina}", cadastro(authz.Escrever), http.HandlerFunc(h.renomearDisciplina))
	rt.handle("DELETE /disciplinas/{disciplina}", cadastro(authz.Escrever), http.HandlerFunc(h.removerDisciplina))

	rt.handle("GET /professores", cadastro(authz.Ler), http.HandlerFunc(h.listarProfessores))
	rt.handle("GET /vinculos", cadastro(authz.Ler), http.HandlerFunc(h.listarVinculos))
	rt.handle("POST /vinculos", cadastro(authz.Escrever), http.HandlerFunc(h.criarVinculo))
	rt.handle("DELETE /vinculos/{vinculo}", cadastro(authz.Escrever), http.HandlerFunc(h.removerVinculo))
}

type turmaJSON struct {
	ID   int64  `json:"id"`
	Nome string `json:"nome"`
}

type disciplinaJSON struct {
	ID   int64  `json:"id"`
	Nome string `json:"nome"`
}

type alunoJSON struct {
	ID            int64  `json:"id"`
	TurmaID       int64  `json:"turma_id"`
	Nome          string `json:"nome"`
	Identificador string `json:"identificador"`
}

type professorJSON struct {
	ID      int64  `json:"id"`
	Usuario string `json:"usuario"`
}

type vinculoJSON struct {
	ID         int64          `json:"id"`
	Professor  professorJSON  `json:"professor"`
	Turma      turmaJSON      `json:"turma"`
	Disciplina disciplinaJSON `json:"disciplina"`
}

func turmaDe(t cadastros.Turma) turmaJSON { return turmaJSON{ID: t.ID, Nome: t.Nome} }

func disciplinaDe(d cadastros.Disciplina) disciplinaJSON {
	return disciplinaJSON{ID: d.ID, Nome: d.Nome}
}

func alunoDe(a cadastros.Aluno) alunoJSON {
	return alunoJSON{ID: a.ID, TurmaID: a.TurmaID, Nome: a.Nome, Identificador: a.Identificador}
}

func professorDe(p cadastros.Professor) professorJSON {
	return professorJSON{ID: p.ID, Usuario: p.Usuario}
}

func vinculoDe(v cadastros.Vinculo) vinculoJSON {
	return vinculoJSON{ID: v.ID, Professor: professorDe(v.Professor), Turma: turmaDe(v.Turma),
		Disciplina: disciplinaDe(v.Disciplina)}
}

// mapear converts a list, never returning nil (the JSON is [] and not null).
func mapear[T, J any](in []T, f func(T) J) []J {
	out := make([]J, 0, len(in))
	for _, v := range in {
		out = append(out, f(v))
	}
	return out
}

type nomeReq struct {
	Nome string `json:"nome"`
}

type alunoReq struct {
	Nome          string `json:"nome"`
	Identificador string `json:"identificador"`
}

// ---- Turmas -----------------------------------------------------------------

func (h cadastroHandlers) listarTurmas(w http.ResponseWriter, r *http.Request) {
	ts, err := h.store.ListarTurmas(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"turmas": mapear(ts, turmaDe)})
}

func (h cadastroHandlers) criarTurma(w http.ResponseWriter, r *http.Request) {
	var req nomeReq
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := h.store.CriarTurma(r.Context(), req.Nome)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, turmaDe(t))
}

func (h cadastroHandlers) obterTurma(w http.ResponseWriter, r *http.Request) {
	t, err := h.store.ObterTurma(r.Context(), pathID(r, "turma"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, turmaDe(t))
}

func (h cadastroHandlers) renomearTurma(w http.ResponseWriter, r *http.Request) {
	var req nomeReq
	if !decodeJSON(w, r, &req) {
		return
	}
	t, err := h.store.RenomearTurma(r.Context(), pathID(r, "turma"), req.Nome)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, turmaDe(t))
}

func (h cadastroHandlers) removerTurma(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "turma")
	err := h.store.RemoverTurma(r.Context(), id)
	if err == nil {
		h.auditar(r, "turma removida", slog.Int64("turma_id", id))
	}
	h.noContent(w, r, err)
}

// ---- Alunos -----------------------------------------------------------------

func (h cadastroHandlers) listarAlunos(w http.ResponseWriter, r *http.Request) {
	as, err := h.store.ListarAlunos(r.Context(), pathID(r, "turma"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alunos": mapear(as, alunoDe)})
}

func (h cadastroHandlers) criarAluno(w http.ResponseWriter, r *http.Request) {
	var req alunoReq
	if !decodeJSON(w, r, &req) {
		return
	}
	a, err := h.store.CriarAluno(r.Context(), pathID(r, "turma"), req.Nome, req.Identificador)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.auditar(r, "aluno criado", slog.Int64("aluno_id", a.ID), slog.Int64("turma_id", a.TurmaID))
	writeJSON(w, http.StatusCreated, alunoDe(a))
}

func (h cadastroHandlers) alterarAluno(w http.ResponseWriter, r *http.Request) {
	var req alunoReq
	if !decodeJSON(w, r, &req) {
		return
	}
	a, err := h.store.AlterarAluno(r.Context(), pathID(r, "turma"), pathID(r, "aluno"), req.Nome, req.Identificador)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.auditar(r, "aluno alterado", slog.Int64("aluno_id", a.ID), slog.Int64("turma_id", a.TurmaID))
	writeJSON(w, http.StatusOK, alunoDe(a))
}

func (h cadastroHandlers) removerAluno(w http.ResponseWriter, r *http.Request) {
	turma, aluno := pathID(r, "turma"), pathID(r, "aluno")
	err := h.store.RemoverAluno(r.Context(), turma, aluno)
	if err == nil {
		h.auditar(r, "aluno removido", slog.Int64("aluno_id", aluno), slog.Int64("turma_id", turma))
	}
	h.noContent(w, r, err)
}

// ---- Disciplinas ------------------------------------------------------------

func (h cadastroHandlers) listarDisciplinas(w http.ResponseWriter, r *http.Request) {
	ds, err := h.store.ListarDisciplinas(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"disciplinas": mapear(ds, disciplinaDe)})
}

func (h cadastroHandlers) criarDisciplina(w http.ResponseWriter, r *http.Request) {
	var req nomeReq
	if !decodeJSON(w, r, &req) {
		return
	}
	d, err := h.store.CriarDisciplina(r.Context(), req.Nome)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, disciplinaDe(d))
}

func (h cadastroHandlers) obterDisciplina(w http.ResponseWriter, r *http.Request) {
	d, err := h.store.ObterDisciplina(r.Context(), pathID(r, "disciplina"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, disciplinaDe(d))
}

func (h cadastroHandlers) renomearDisciplina(w http.ResponseWriter, r *http.Request) {
	var req nomeReq
	if !decodeJSON(w, r, &req) {
		return
	}
	d, err := h.store.RenomearDisciplina(r.Context(), pathID(r, "disciplina"), req.Nome)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, disciplinaDe(d))
}

func (h cadastroHandlers) removerDisciplina(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "disciplina")
	err := h.store.RemoverDisciplina(r.Context(), id)
	if err == nil {
		h.auditar(r, "disciplina removida", slog.Int64("disciplina_id", id))
	}
	h.noContent(w, r, err)
}

// ---- Professores e vínculos ------------------------------------------------

func (h cadastroHandlers) listarProfessores(w http.ResponseWriter, r *http.Request) {
	ps, err := h.store.ListarProfessores(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"professores": mapear(ps, professorDe)})
}

func (h cadastroHandlers) listarVinculos(w http.ResponseWriter, r *http.Request) {
	vs, err := h.store.ListarVinculos(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"vinculos": mapear(vs, vinculoDe)})
}

func (h cadastroHandlers) criarVinculo(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ProfessorID  int64 `json:"professor_id"`
		TurmaID      int64 `json:"turma_id"`
		DisciplinaID int64 `json:"disciplina_id"`
	}
	if !decodeJSON(w, r, &req) {
		return
	}
	v, err := h.store.CriarVinculo(r.Context(), req.ProfessorID, req.TurmaID, req.DisciplinaID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	h.auditar(r, "vínculo criado", slog.Int64("vinculo_id", v.ID), slog.Int64("professor_id", v.Professor.ID),
		slog.Int64("turma_id", v.Turma.ID), slog.Int64("disciplina_id", v.Disciplina.ID))
	writeJSON(w, http.StatusCreated, vinculoDe(v))
}

func (h cadastroHandlers) removerVinculo(w http.ResponseWriter, r *http.Request) {
	id := pathID(r, "vinculo")
	err := h.store.RemoverVinculo(r.Context(), id)
	if err == nil {
		h.auditar(r, "vínculo removido", slog.Int64("vinculo_id", id))
	}
	h.noContent(w, r, err)
}

// auditar logs a registry change with who made it. Only ids: no student name.
func (h cadastroHandlers) auditar(r *http.Request, msg string, attrs ...slog.Attr) {
	var quem int64
	if u, ok := UsuarioFrom(r.Context()); ok {
		quem = u.ID
	}
	attrs = append([]slog.Attr{
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.Int64("usuario_id", quem),
	}, attrs...)
	h.logger.LogAttrs(r.Context(), slog.LevelInfo, msg, attrs...)
}

func (h cadastroHandlers) noContent(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// fail maps a registry error to a generic client response; details go only to the log.
func (h cadastroHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, cadastros.ErrDadosInvalidos):
		writeError(w, http.StatusBadRequest, "dados_invalidos")
	case errors.Is(err, cadastros.ErrReferenciaInvalida):
		writeError(w, http.StatusBadRequest, "referencia_invalida")
	case errors.Is(err, cadastros.ErrNaoEncontrado):
		writeError(w, http.StatusNotFound, "nao_encontrado")
	case errors.Is(err, cadastros.ErrVinculoExistente):
		writeError(w, http.StatusConflict, "vinculo_existente")
	case errors.Is(err, cadastros.ErrAlunoExistente):
		writeError(w, http.StatusConflict, "aluno_existente")
	case errors.Is(err, cadastros.ErrEmUso):
		writeError(w, http.StatusConflict, "em_uso")
	default:
		h.logger.LogAttrs(r.Context(), slog.LevelError, "cadastro request failed",
			slog.String("request_id", requestIDFrom(r.Context())),
			slog.String("path", r.URL.Path),
			slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "erro_interno")
	}
}
