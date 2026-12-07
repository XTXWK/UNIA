package httpapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"regexp"
	"slices"
	"strconv"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
)

// politica is the authorization rule of one route. Every route has one: the router
// refuses to register a route without it (see router.handle).
type politica struct {
	publica bool
	// exigeRecurso is false for autenticado(): any role with a live session.
	exigeRecurso bool
	acao         authz.Acao
	recurso      authz.Recurso
	alvo         extrator
}

// extrator finds the target (class and subject) of a request. params lists the
// path values it reads: the router refuses a route whose pattern has a path value
// the extractor does not check, so an id in the path can never skip the policy
// (e.g. {prova} needs an extractor that loads the exam's class and subject).
type extrator struct {
	params []string
	fn     func(*http.Request) (authz.Alvo, error)
}

// publica lets anyone in, without a session (health check and anonymous auth).
func publica() *politica { return &politica{publica: true} }

// autenticado requires a live session of any role and checks no resource. Use it
// only for data about the caller themself, such as GET /auth/sessao.
func autenticado() *politica { return &politica{} }

// exige requires a live session and a grant from authz.Autorizar for acao on
// recurso, at the target the extractor finds in the request.
func exige(acao authz.Acao, recurso authz.Recurso, alvo extrator) *politica {
	if alvo.fn == nil {
		panic("httpapi: exige sem extrator de alvo; use semAlvo quando o recurso não tem turma nem disciplina")
	}
	return &politica{exigeRecurso: true, acao: acao, recurso: recurso, alvo: alvo}
}

var errAlvoInvalido = errors.New("httpapi: invalid target id")

// semAlvo is the target of resources that belong to no class or subject.
var semAlvo = extrator{fn: func(*http.Request) (authz.Alvo, error) { return authz.Alvo{}, nil }}

// alvoDoCaminho reads the {turma} and {disciplina} path values, when the pattern
// has them. Ids must be positive integers.
var alvoDoCaminho = extrator{params: []string{"turma", "disciplina"}, fn: lerAlvoDoCaminho}

func lerAlvoDoCaminho(r *http.Request) (authz.Alvo, error) {
	var a authz.Alvo
	for _, p := range []struct {
		nome string
		dst  *int64
	}{{"turma", &a.TurmaID}, {"disciplina", &a.DisciplinaID}} {
		v := r.PathValue(p.nome)
		if v == "" {
			continue
		}
		id, err := idPositivo(v)
		if err != nil {
			return authz.Alvo{}, err
		}
		*p.dst = id
	}
	return a, nil
}

// alvoDoMaterial reads the class and subject of the {material} in the path from
// the database: the target never comes from the client. A material that does not
// exist gives an empty target, which the policy denies with the same 403 as a
// material of another professor, so a guessed id learns nothing. {aluno}, on the
// delivery routes, is only validated here; the service finds the student only
// within the material's class.
func alvoDoMaterial(svc *materiais.Service) extrator {
	return extrator{params: []string{"material", "aluno"}, fn: func(r *http.Request) (authz.Alvo, error) {
		mid, err := idPositivo(r.PathValue("material"))
		if err != nil {
			return authz.Alvo{}, err
		}
		if v := r.PathValue("aluno"); v != "" {
			if _, err := idPositivo(v); err != nil {
				return authz.Alvo{}, err
			}
		}
		turma, disciplina, err := svc.Alvo(r.Context(), mid)
		if errors.Is(err, materiais.ErrNaoEncontrado) {
			return authz.Alvo{}, nil
		}
		if err != nil {
			return authz.Alvo{}, err
		}
		return authz.Alvo{TurmaID: turma, DisciplinaID: disciplina}, nil
	}}
}

// alvoDaProva reads the class and subject of the {prova} in the path from the
// database, like alvoDoMaterial: a missing exam gives an empty target, denied
// with the same 403 as an exam of another professor.
func alvoDaProva(svc *provas.Service) extrator {
	return extrator{params: []string{"prova"}, fn: func(r *http.Request) (authz.Alvo, error) {
		pid, err := idPositivo(r.PathValue("prova"))
		if err != nil {
			return authz.Alvo{}, err
		}
		turma, disciplina, err := svc.Alvo(r.Context(), pid)
		if errors.Is(err, provas.ErrNaoEncontrado) {
			return authz.Alvo{}, nil
		}
		if err != nil {
			return authz.Alvo{}, err
		}
		return authz.Alvo{TurmaID: turma, DisciplinaID: disciplina}, nil
	}}
}

// cadastro requires the Cadastro resource (the Administrator's registry). Its
// routes may carry {turma}, {disciplina}, {aluno} and {vinculo} ids: they are
// validated, and the handler looks the record up itself. The rule for Cadastro
// is granted by role alone, so the target is never needed.
func cadastro(acao authz.Acao) *politica { return exige(acao, authz.Cadastro, idsDoCadastro) }

var idsDoCadastro = extrator{params: []string{"turma", "disciplina", "aluno", "vinculo"}, fn: lerIDsDoCadastro}

func lerIDsDoCadastro(r *http.Request) (authz.Alvo, error) {
	for _, nome := range []string{"turma", "disciplina", "aluno", "vinculo"} {
		if v := r.PathValue(nome); v != "" {
			if _, err := idPositivo(v); err != nil {
				return authz.Alvo{}, err
			}
		}
	}
	return authz.Alvo{}, nil
}

func idPositivo(v string) (int64, error) {
	id, err := strconv.ParseInt(v, 10, 64)
	if err != nil || id <= 0 {
		return 0, errAlvoInvalido
	}
	return id, nil
}

// pathID returns a path value the route policy has already validated.
func pathID(r *http.Request, nome string) int64 {
	id, _ := idPositivo(r.PathValue(nome))
	return id
}

// pathParamRe finds the {name} or {name...} path values of a ServeMux pattern.
var pathParamRe = regexp.MustCompile(`\{([^}.]+)(?:\.\.\.)?\}`)

type rota struct {
	pattern  string
	politica *politica
}

// router hides the ServeMux so the only way to add a route is handle, which
// requires a policy. rotas lists them for the tests.
type router struct {
	mux      *http.ServeMux
	lista    []rota
	logger   *slog.Logger
	authSvc  *auth.Service
	sujeitos *authz.Store
}

func (rt *router) ServeHTTP(w http.ResponseWriter, r *http.Request) { rt.mux.ServeHTTP(w, r) }

func (rt *router) rotas() []rota { return append([]rota(nil), rt.lista...) }

func (rt *router) handle(pattern string, p *politica, h http.Handler) {
	if p == nil {
		panic("httpapi: rota " + pattern + " sem política de autorização")
	}
	for _, m := range pathParamRe.FindAllStringSubmatch(pattern, -1) {
		if p.publica || !slices.Contains(p.alvo.params, m[1]) {
			panic("httpapi: rota " + pattern + ": a política não confere o parâmetro {" + m[1] + "}")
		}
	}
	rt.lista = append(rt.lista, rota{pattern: pattern, politica: p})
	if p.publica {
		rt.mux.Handle(pattern, h)
		return
	}
	rt.mux.Handle(pattern, rt.guard(p, h))
}

type sujeitoKey struct{}

// SujeitoFrom returns the subject (role and links) loaded by the policy of routes
// built with exige.
func SujeitoFrom(ctx context.Context) (authz.Sujeito, bool) {
	s, ok := ctx.Value(sujeitoKey{}).(authz.Sujeito)
	return s, ok
}

// guard runs the policy: session → target → subject (read from the database on
// every request) → authz.Autorizar. Denial is 403 acesso_negado whether or not the
// resource exists, decided before the handler touches it.
func (rt *router) guard(p *politica, next http.Handler) http.Handler {
	ah := authHandlers{logger: rt.logger, svc: rt.authSvc}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Responses behind a session carry user data: keep them out of caches.
		w.Header().Set("Cache-Control", "no-store")
		c, err := r.Cookie(SessionCookie)
		if err != nil || c.Value == "" {
			writeError(w, http.StatusUnauthorized, "nao_autenticado")
			return
		}
		u, err := rt.authSvc.Autenticar(r.Context(), c.Value)
		if err != nil {
			ah.fail(w, r, err)
			return
		}
		ctx := context.WithValue(r.Context(), usuarioKey{}, u)
		if !p.exigeRecurso {
			next.ServeHTTP(w, r.WithContext(ctx))
			return
		}
		alvo, err := p.alvo.fn(r)
		if errors.Is(err, errAlvoInvalido) {
			writeError(w, http.StatusBadRequest, "requisicao_invalida")
			return
		}
		if err != nil {
			rt.internalError(w, r, "resolve target", err)
			return
		}
		sj, err := rt.sujeitos.CarregarSujeito(ctx, u.ID)
		if err == nil {
			err = authz.Autorizar(sj, p.acao, p.recurso, alvo)
		}
		if errors.Is(err, authz.ErrNegado) {
			rt.logger.LogAttrs(ctx, slog.LevelWarn, "acesso negado",
				slog.String("request_id", requestIDFrom(ctx)),
				slog.Int64("usuario_id", u.ID),
				slog.String("recurso", p.recurso.String()),
				slog.String("acao", p.acao.String()),
				slog.String("path", r.URL.Path))
			writeError(w, http.StatusForbidden, "acesso_negado")
			return
		}
		if err != nil {
			rt.internalError(w, r, "load subject", err)
			return
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(ctx, sujeitoKey{}, sj)))
	})
}

func (rt *router) internalError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	rt.logger.LogAttrs(r.Context(), slog.LevelError, "authorization failed: "+msg,
		slog.String("request_id", requestIDFrom(r.Context())),
		slog.String("path", r.URL.Path),
		slog.String("error", err.Error()))
	writeError(w, http.StatusInternalServerError, "erro_interno")
}
