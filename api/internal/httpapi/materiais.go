package httpapi

import (
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
)

const (
	// folgaMultipart is room for the multipart framing and the title around the file.
	folgaMultipart = 64 << 10
	// memoriaMultipart is how much of the upload stays in memory; the rest goes to a
	// temporary file, removed at the end of the request.
	memoriaMultipart = 1 << 20
	// prazoUpload replaces the server's 15 s read timeout on the upload route only,
	// so a large file from a phone still arrives.
	prazoUpload = 2 * time.Minute
)

// materiaisHandlers serve the class materials and delivery tracking (A5). Every
// route uses the Material resource: only the professor with the exact class +
// subject link reaches them; the Administrator never does.
type materiaisHandlers struct {
	logger *slog.Logger
	svc    *materiais.Service
	// origemWeb is WEB_BASE_URL, the only browser origin allowed to upload.
	origemWeb string
}

func (h materiaisHandlers) register(rt *router) {
	porMaterial := alvoDoMaterial(h.svc)
	rt.handle("GET /turmas/{turma}/disciplinas/{disciplina}/materiais",
		exige(authz.Ler, authz.Material, alvoDoCaminho), http.HandlerFunc(h.listar))
	rt.handle("POST /turmas/{turma}/disciplinas/{disciplina}/materiais",
		exige(authz.Escrever, authz.Material, alvoDoCaminho), http.HandlerFunc(h.criar))
	rt.handle("GET /materiais/{material}/download",
		exige(authz.Ler, authz.Material, porMaterial), http.HandlerFunc(h.download))
	rt.handle("GET /materiais/{material}/entregas",
		exige(authz.Ler, authz.Material, porMaterial), http.HandlerFunc(h.listarEntregas))
	rt.handle("PUT /materiais/{material}/entregas/{aluno}",
		exige(authz.Escrever, authz.Material, porMaterial), http.HandlerFunc(h.marcarEntrega))
	rt.handle("DELETE /materiais/{material}/entregas/{aluno}",
		exige(authz.Escrever, authz.Material, porMaterial), http.HandlerFunc(h.desmarcarEntrega))
}

// materialJSON is closed: no object key and no uploader.
type materialJSON struct {
	ID           int64     `json:"id"`
	TurmaID      int64     `json:"turma_id"`
	DisciplinaID int64     `json:"disciplina_id"`
	Titulo       string    `json:"titulo"`
	NomeArquivo  string    `json:"nome_arquivo"`
	Tipo         string    `json:"tipo"`
	Tamanho      int64     `json:"tamanho"`
	CriadoEm     time.Time `json:"criado_em"`
	Entregues    int       `json:"entregues"`
	TotalAlunos  int       `json:"total_alunos"`
}

func materialDe(m materiais.Material) materialJSON {
	return materialJSON{ID: m.ID, TurmaID: m.TurmaID, DisciplinaID: m.DisciplinaID, Titulo: m.Titulo,
		NomeArquivo: m.NomeArquivo, Tipo: m.Tipo, Tamanho: m.Tamanho, CriadoEm: m.CriadoEm.UTC(),
		Entregues: m.Entregues, TotalAlunos: m.TotalAlunos}
}

type entregaJSON struct {
	ID            int64      `json:"id"`
	Nome          string     `json:"nome"`
	Identificador string     `json:"identificador"`
	EntregueEm    *time.Time `json:"entregue_em"`
}

func entregaDe(e materiais.Entrega) entregaJSON {
	j := entregaJSON{ID: e.AlunoID, Nome: e.Nome, Identificador: e.Identificador}
	if e.EntregueEm != nil {
		t := e.EntregueEm.UTC()
		j.EntregueEm = &t
	}
	return j
}

func (h materiaisHandlers) listar(w http.ResponseWriter, r *http.Request) {
	ms, err := h.svc.Listar(r.Context(), pathID(r, "turma"), pathID(r, "disciplina"))
	if err != nil {
		h.erro(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"materiais": mapear(ms, materialDe)})
}

func (h materiaisHandlers) criar(w http.ResponseWriter, r *http.Request) {
	sj, ok := SujeitoFrom(r.Context())
	if !ok {
		h.erro(w, r, errors.New("subject missing from context"))
		return
	}
	if !h.mesmaOrigem(r) {
		h.logger.LogAttrs(r.Context(), slog.LevelWarn, "upload de outra origem recusado",
			slog.String("request_id", requestIDFrom(r.Context())),
			slog.Int64("usuario_id", sj.UsuarioID))
		writeError(w, http.StatusForbidden, "acesso_negado")
		return
	}
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(prazoUpload)) // not supported in tests; the default then stays
	_ = rc.SetWriteDeadline(time.Now().Add(prazoUpload + 15*time.Second))

	r.Body = http.MaxBytesReader(w, r.Body, h.svc.MaxBytes()+folgaMultipart)
	// Bounded: the body is capped by MaxBytesReader above, and Go caps parts and headers.
	if err := r.ParseMultipartForm(memoriaMultipart); err != nil { //nolint:gosec // G120: corpo limitado acima
		if mbe := (*http.MaxBytesError)(nil); errors.As(err, &mbe) {
			writeError(w, http.StatusRequestEntityTooLarge, "arquivo_grande_demais")
			return
		}
		writeError(w, http.StatusBadRequest, "requisicao_invalida")
		return
	}
	defer func() { _ = r.MultipartForm.RemoveAll() }()
	arquivos, titulos := r.MultipartForm.File["arquivo"], r.MultipartForm.Value["titulo"]
	if len(arquivos) != 1 || len(titulos) != 1 {
		writeError(w, http.StatusBadRequest, "requisicao_invalida")
		return
	}
	fh := arquivos[0]
	f, err := fh.Open()
	if err != nil {
		h.erro(w, r, err)
		return
	}
	defer func() { _ = f.Close() }()
	m, err := h.svc.Criar(r.Context(), materiais.NovoMaterial{
		TurmaID: pathID(r, "turma"), DisciplinaID: pathID(r, "disciplina"), EnviadoPor: sj.UsuarioID,
		Titulo: titulos[0], NomeArquivo: fh.Filename, Tamanho: fh.Size, Conteudo: f,
	})
	if err != nil {
		h.erro(w, r, err)
		return
	}
	h.logger.LogAttrs(r.Context(), slog.LevelInfo, "material enviado",
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.Int64("usuario_id", sj.UsuarioID),
		slog.Int64("material_id", m.ID),
		slog.Int64("tamanho", m.Tamanho))
	writeJSON(w, http.StatusCreated, materialDe(m))
}

// mesmaOrigem is the CSRF check of the upload. The JSON routes are protected by
// requiring application/json, which a cross-site form cannot send; multipart is a
// "simple" CORS type, so here the Origin must be the front (WEB_BASE_URL). A
// browser always sends Origin on a POST; without it, Sec-Fetch-Site must not say
// cross-site. Callers that are not browsers (curl) send neither and pass: the
// cookie still has to be valid.
func (h materiaisHandlers) mesmaOrigem(r *http.Request) bool {
	if o := r.Header.Get("Origin"); o != "" {
		return h.origemWeb != "" && o == h.origemWeb
	}
	return r.Header.Get("Sec-Fetch-Site") != "cross-site"
}

// download answers the signed link as JSON; it runs only after the policy granted
// reading this material. The link itself never reaches the logs.
func (h materiaisHandlers) download(w http.ResponseWriter, r *http.Request) {
	link, err := h.svc.LinkDownload(r.Context(), pathID(r, "material"))
	if err != nil {
		h.erro(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"url": link.URL, "expira_em": link.ExpiraEm.UTC().Format(time.RFC3339),
	})
}

func (h materiaisHandlers) listarEntregas(w http.ResponseWriter, r *http.Request) {
	es, err := h.svc.ListarEntregas(r.Context(), pathID(r, "material"))
	if err != nil {
		h.erro(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"alunos": mapear(es, entregaDe)})
}

func (h materiaisHandlers) marcarEntrega(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.MarcarEntrega(r.Context(), pathID(r, "material"), pathID(r, "aluno")); err != nil {
		h.erro(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h materiaisHandlers) desmarcarEntrega(w http.ResponseWriter, r *http.Request) {
	if err := h.svc.DesmarcarEntrega(r.Context(), pathID(r, "material"), pathID(r, "aluno")); err != nil {
		h.erro(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// erro maps domain errors to their codes; anything else is logged and answered
// with the generic erro_interno.
func (h materiaisHandlers) erro(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, materiais.ErrGrandeDemais):
		writeError(w, http.StatusRequestEntityTooLarge, "arquivo_grande_demais")
	case errors.Is(err, materiais.ErrTipoNaoPermitido):
		writeError(w, http.StatusUnsupportedMediaType, "tipo_nao_permitido")
	case errors.Is(err, materiais.ErrDadosInvalidos):
		writeError(w, http.StatusBadRequest, "dados_invalidos")
	case errors.Is(err, materiais.ErrAlunoNaoEncontrado):
		writeError(w, http.StatusNotFound, "aluno_nao_encontrado")
	case errors.Is(err, materiais.ErrNaoEncontrado):
		// Materials are never deleted; same answer as the policy for a missing id.
		writeError(w, http.StatusForbidden, "acesso_negado")
	default:
		h.logger.LogAttrs(r.Context(), slog.LevelError, "materiais request failed",
			slog.String("request_id", requestIDFrom(r.Context())),
			slog.String("path", r.URL.Path),
			slog.String("error", err.Error()))
		writeError(w, http.StatusInternalServerError, "erro_interno")
	}
}
