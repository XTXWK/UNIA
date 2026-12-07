# API (Go)
- Estilo: Uber Go Style Guide. `gofmt`, `go vet` e linter configurado no CI.
- Poucas dependências. Proponha no plano o roteador e o driver do Postgres antes de adicionar.
- Pacotes em `internal/` por domínio (auth, materiais, provas, correção). Handlers finos, regra de negócio testável sem HTTP.
- Toda rota passa pela política central de autorização. Teste de matriz papel x recurso obrigatório.
- Erros: devolver mensagem genérica ao cliente, detalhe só no log estruturado.
- Mudou rota? Atualize `docs/spec/openapi.yaml` no mesmo PR.
