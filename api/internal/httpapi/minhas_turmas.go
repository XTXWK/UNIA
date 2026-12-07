package httpapi

import (
	"log/slog"
	"net/http"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
)

// minhasTurmasHandlers serve GET /eu/turmas (A3c): the professor's own classes,
// with the subjects they teach there and the students. The policy grants it by
// role (resource MinhasTurmas); the query is scoped to the session's user, never
// to an id from the request. The Administrator gets 403.
//
// The response reuses the closed Turma, Disciplina and Aluno types: it never
// carries exams, grades or sheet readings.
type minhasTurmasHandlers struct {
	logger *slog.Logger
	store  *cadastros.Store
}

func (h minhasTurmasHandlers) register(rt *router) {
	rt.handle("GET /eu/turmas", exige(authz.Ler, authz.MinhasTurmas, semAlvo), http.HandlerFunc(h.listar))
}

type minhaTurmaJSON struct {
	ID          int64            `json:"id"`
	Nome        string           `json:"nome"`
	Disciplinas []disciplinaJSON `json:"disciplinas"`
	Alunos      []alunoJSON      `json:"alunos"`
}

func minhaTurmaDe(t cadastros.TurmaDoProfessor) minhaTurmaJSON {
	return minhaTurmaJSON{ID: t.Turma.ID, Nome: t.Turma.Nome,
		Disciplinas: mapear(t.Disciplinas, disciplinaDe), Alunos: mapear(t.Alunos, alunoDe)}
}

func (h minhasTurmasHandlers) listar(w http.ResponseWriter, r *http.Request) {
	sj, ok := SujeitoFrom(r.Context())
	if !ok {
		// guard always sets the subject for exige(); missing means a wiring bug.
		h.erroInterno(w, r, errSujeitoAusente)
		return
	}
	ts, err := h.store.ListarTurmasDoProfessor(r.Context(), sj.UsuarioID)
	if err != nil {
		h.erroInterno(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"turmas": mapear(ts, minhaTurmaDe)})
}

// erroInterno logs the detail and answers the generic erro_interno.
func (h minhasTurmasHandlers) erroInterno(w http.ResponseWriter, r *http.Request, err error) {
	h.logger.LogAttrs(r.Context(), slog.LevelError, "minhas turmas request failed",
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.String("path", r.URL.Path),
		slog.String("error", err.Error()))
	writeError(w, http.StatusInternalServerError, "erro_interno")
}
