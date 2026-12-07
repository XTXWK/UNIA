// Package httpapi wires the HTTP routes of the API.
package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/authz"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/inicio"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
)

// Pinger reports whether the database answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// Servicos are the domain services behind the routes. Fields may be nil only in
// tests that never reach the handlers (e.g. /healthz alone, or denied requests).
type Servicos struct {
	Auth      *auth.Service
	Sujeitos  *authz.Store
	Cadastros *cadastros.Store
	Inicio    *inicio.Store
	Materiais *materiais.Service
	Provas    *provas.Service
	// WebBaseURL is the front-end origin; uploads from any other origin are refused.
	WebBaseURL string
}

// NewHandler returns the root handler with every route and middleware.
func NewHandler(logger *slog.Logger, db Pinger, s Servicos) http.Handler {
	return wrapMiddleware(logger, newRouter(logger, db, s))
}

// newRouter registers every route of the API, each with its authorization policy.
func newRouter(logger *slog.Logger, db Pinger, s Servicos) *router {
	rt := &router{mux: http.NewServeMux(), logger: logger, authSvc: s.Auth, sujeitos: s.Sujeitos}
	rt.handle("GET /healthz", publica(), healthHandler(logger, db))
	authHandlers{logger: logger, svc: s.Auth}.register(rt)
	cadastroHandlers{logger: logger, store: s.Cadastros}.register(rt)
	minhasTurmasHandlers{logger: logger, store: s.Cadastros}.register(rt)
	inicioHandlers{logger: logger, store: s.Inicio}.register(rt)
	materiaisHandlers{logger: logger, svc: s.Materiais, origemWeb: s.WebBaseURL}.register(rt)
	provasHandlers{logger: logger, svc: s.Provas}.register(rt)
	return rt
}

func wrapMiddleware(logger *slog.Logger, h http.Handler) http.Handler {
	return accessLog(logger, requestID(noStoreAuth(h)))
}

// noStoreAuth keeps auth responses (user data, cookies) out of every cache.
func noStoreAuth(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/auth/") {
			w.Header().Set("Cache-Control", "no-store")
		}
		next.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
