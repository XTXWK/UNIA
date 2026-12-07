package httpapi

import (
	"errors"
	"log/slog"
	"net/http"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/inicio"
)

// inicioHandlers serve the home-screen summaries (A4). Each route belongs to one
// role through its own resource in the policy, so a role never receives the
// other's summary. The JSON types are closed: only what each screen needs.
type inicioHandlers struct {
	logger *slog.Logger
	store  *inicio.Store
}

func (h inicioHandlers) register(rt *router) {
	rt.handle("GET /inicio/professor", exige(authz.Ler, authz.InicioProfessor, semAlvo), http.HandlerFunc(h.professor))
	rt.handle("GET /inicio/administrador", exige(authz.Ler, authz.InicioAdministrador, semAlvo), http.HandlerFunc(h.administrador))
}

// errSujeitoAusente is logged when a handler runs without the subject that
// exige() always loads: a wiring bug, answered as 500 like /eu/turmas.
var errSujeitoAusente = errors.New("subject missing from context")

type vinculoDoProfessorJSON struct {
	ID          int64          `json:"id"`
	Turma       turmaJSON      `json:"turma"`
	Disciplina  disciplinaJSON `json:"disciplina"`
	TotalAlunos int64          `json:"total_alunos"`
}

type inicioProfessorJSON struct {
	Vinculos []vinculoDoProfessorJSON `json:"vinculos"`
}

type inicioAdministradorJSON struct {
	Turmas                    int64 `json:"turmas"`
	Disciplinas               int64 `json:"disciplinas"`
	Alunos                    int64 `json:"alunos"`
	Professores               int64 `json:"professores"`
	Vinculos                  int64 `json:"vinculos"`
	ProfessoresSemVinculo     int64 `json:"professores_sem_vinculo"`
	ProfessoresNaoConfirmados int64 `json:"professores_nao_confirmados"`
	TurmasSemVinculo          int64 `json:"turmas_sem_vinculo"`
}

func (h inicioHandlers) professor(w http.ResponseWriter, r *http.Request) {
	// The subject was loaded by the policy; the id never comes from the request.
	sj, ok := SujeitoFrom(r.Context())
	if !ok {
		// guard always sets the subject for exige(); missing means a wiring bug.
		h.fail(w, r, errSujeitoAusente)
		return
	}
	if sj.Papel != authz.Professor {
		// Defense in depth: the policy already allowed only the professor.
		writeError(w, http.StatusForbidden, "acesso_negado")
		return
	}
	res, err := h.store.ResumoProfessor(r.Context(), sj.UsuarioID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inicioProfessorJSON{Vinculos: mapear(res.Vinculos, func(v inicio.VinculoDoProfessor) vinculoDoProfessorJSON {
		return vinculoDoProfessorJSON{
			ID:          v.ID,
			Turma:       turmaJSON{ID: v.Turma.ID, Nome: v.Turma.Nome},
			Disciplina:  disciplinaJSON{ID: v.Disciplina.ID, Nome: v.Disciplina.Nome},
			TotalAlunos: v.TotalAlunos,
		}
	})})
}

func (h inicioHandlers) administrador(w http.ResponseWriter, r *http.Request) {
	sj, ok := SujeitoFrom(r.Context())
	if !ok {
		h.fail(w, r, errSujeitoAusente)
		return
	}
	if sj.Papel != authz.Administrador {
		// Defense in depth: the policy already allowed only the Administrator.
		writeError(w, http.StatusForbidden, "acesso_negado")
		return
	}
	res, err := h.store.ResumoAdministrador(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inicioAdministradorJSON{
		Turmas: res.Turmas, Disciplinas: res.Disciplinas, Alunos: res.Alunos,
		Professores: res.Professores, Vinculos: res.Vinculos,
		ProfessoresSemVinculo:     res.ProfessoresSemVinculo,
		ProfessoresNaoConfirmados: res.ProfessoresNaoConfirmado,
		TurmasSemVinculo:          res.TurmasSemVinculo,
	})
}

func (h inicioHandlers) fail(w http.ResponseWriter, r *http.Request, err error) {
	h.logger.LogAttrs(r.Context(), slog.LevelError, "home summary failed",
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.String("path", r.URL.Path),
		slog.String("error", err.Error()))
	writeError(w, http.StatusInternalServerError, "erro_interno")
}
