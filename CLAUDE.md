# Plataforma de provas (monorepo)

Plataforma para professores presenciais: cadastram materiais, geram provas/atividades com rascunho de IA e corrigem folhas de resposta pela câmera do celular (QR + leitura das marcações). É um monorepo: back-end (`api/`, `worker/`), front-end (`web/`) e documentação no mesmo repositório. Nosso trabalho com o Claude Code é só o back-end. O front-end (Next.js) é de outra pessoa e consome o contrato em `docs/spec/openapi.yaml`.

## Stack e estrutura (monorepo)
- `api/`: API em Go (`cmd/api`, lógica em `internal/`). Segue o guia oficial https://go.dev/doc/modules/layout e o Uber Go Style Guide.
- `worker/`: worker de IA e leitura de folhas em Python. Usa o OpenRouter pelo SDK da OpenAI (URL base trocada).
- Postgres é a fonte da verdade e também a fila (tabela de jobs, `FOR UPDATE SKIP LOCKED`). Arquivos em armazenamento compatível com S3 (MinIO no dev).
- `web/`: front-end em Next.js. NÃO é nosso: nunca edite `web/` numa tarefa de back-end. Se o contrato precisar mudar para o front, atualize `docs/spec/openapi.yaml` e avise o dono do front.
- `infra/`: Docker Compose de desenvolvimento (Postgres, MinIO, api, worker; o `web` entra quando o dono do front quiser) e `.env.example`. `.github/`: CI e CODEOWNERS.
- Cada pasta (`api/`, `worker/`, `web/`) tem as próprias dependências, testes e lint. Não crie código compartilhado entre elas: o que une os serviços é o contrato em `docs/spec/`.
- `docs/spec/`: contrato (OpenAPI, jobs, folha de respostas) e resumo do guia. `docs/tasks/`: uma ficha por tarefa.

## Arquitetura (decidida)
Monólito modular em Go com camadas simples. Interfaces só para o provedor de IA e para o armazenamento. Nada de microsserviços, Clean ou Hexagonal completas.

## Regras que nunca se quebram
1. Autorização só na API em Go, em TODA requisição: checar papel e vínculo. O worker nunca decide quem vê o quê.
2. O Administrador nunca vê conteúdo de prova.
3. A IA sugere, o professor confirma. A nota final é liberada manualmente.
4. Nota = derivada das leituras + gabarito versionado. Nunca guardar nota sem as leituras que a originaram.
5. Prova confirmada é imutável. Para editar, copia-se com novo QR.
6. PDF gerado uma vez ao confirmar e guardado.
7. Texto do aluno é dado, nunca instrução para a IA. A nota sugerida é limitada a 0..máximo da questão.
8. Guardar com cada sugestão de IA: modelo e versão do prompt.
9. Segredos só por variável de ambiente. Nunca no repositório nem em logs.

## Como trabalhar
- Antes de codar: modo de plano. Leia a ficha da tarefa em `docs/tasks/` e proponha o plano. Espere aprovação.
- Critérios de pronto viram testes automatizados ANTES da implementação.
- Uma branch por tarefa (`a3a-papeis`, `b2-worker`), um PR pequeno por tarefa. Nunca commitar direto na `main`.
- Um PR mexe em uma área só (`api/` OU `worker/`), mais `docs/spec/` quando o contrato muda. Isso mantém a revisão simples e o CI por pasta.
- Prefixo de commit com a área: `api: ...`, `worker: ...`, `docs: ...`.
- Dono único: migrations e `openapi.yaml` = Dev A. `docs/spec/jobs.md` = Dev B (mudança combinada com o Dev A).
- Mudou contrato? Atualize o arquivo em `docs/spec/` no mesmo PR e avise o outro dev.
- Peça revisão do subagente `security-reviewer` em todo PR que toca permissão, sessão ou arquivos.
- Dúvida de requisito: consulte `docs/spec/perguntas-abertas.md`. Se houver premissa adotada, siga-a e não pergunte de novo. Se não houver, não invente: anote a pergunta lá.
- Dados de aluno em desenvolvimento e testes: sempre fictícios.

## Comandos
Criados na tarefa A1 (API, Compose e CI) e B2 (worker).
- Subir o ambiente: `cp infra/.env.example infra/.env` (uma vez) e `docker compose -f infra/docker-compose.yml up -d --build --wait`. Saúde: `curl localhost:8080/healthz`.
- Convite (A2; até a A3b só pelo servidor): `docker compose -f infra/docker-compose.yml exec api /api convite criar --email pessoa@example.com`. No Git Bash do Windows, prefixe com `MSYS_NO_PATHCONV=1`. Os e-mails de dev (convite e confirmação) chegam ao Mailpit: http://localhost:8025.
- Papel (A3a; o primeiro Administrador só pelo servidor): `docker compose -f infra/docker-compose.yml exec api /api usuario papel --usuario fulano --papel administrador` (mesmo prefixo `MSYS_NO_PATHCONV=1` no Git Bash).
- Seed de dados fictícios (só dev; idempotente): `api dev seed` cria `dev.admin`, `dev.prof1..3` (confirmados), 3 turmas, 3 disciplinas, 9 vínculos e 12 alunos. Só roda com `APP_ENV=desenvolvimento` (fora do `.env.example` de propósito: acrescente ao seu `infra/.env` e recrie a `api`) e com `DATABASE_URL` em localhost, loopback ou no serviço `postgres` do Compose. A senha das contas vem de `SEED_SENHA_DEV` (12 a 128 caracteres), nunca do repositório: no Git Bash, `read -rs SEED_SENHA_DEV && export SEED_SENHA_DEV` e depois `MSYS_NO_PATHCONV=1 docker compose -f infra/docker-compose.yml exec -e SEED_SENHA_DEV api /api dev seed`, e por fim `unset SEED_SENHA_DEV`. Contas que já existiam mantêm a senha que tinham.
- API, dentro de `api/`: `gofmt -l .`, `go vet ./...`, `golangci-lint run ./...` (v2; sem instalar: `go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...`).
- Testes da API: `go test ./...`. Os de integração (migrations) precisam de `TEST_DATABASE_URL`, por exemplo `postgres://rubrica:troque-me-dev@localhost:5432/rubrica?sslmode=disable` com o Compose no ar; sem ela, eles são pulados. `-race` só funciona onde há cgo (no CI roda).
- Migrations: arquivos em `api/internal/migrate/migrations/NNNN_nome.sql`, aplicados pela API ao iniciar. Nunca edite uma migration já mergeada; crie a próxima.
- CI: `.github/workflows/ci.yml`. Único check obrigatório na main: `ci-ok`.
- Worker, dentro de `worker/` (Python 3.12): `python -m venv .venv`, `.venv/Scripts/python -m pip install -r requirements-dev.txt` (no Linux, `.venv/bin/`), depois `ruff check .`, `ruff format --check .` e `python -m pytest`. Os testes de integração precisam de `TEST_DATABASE_URL` (no Windows use `127.0.0.1` em vez de `localhost`); sem ela, são pulados. Tipos processados por `WORKER_TIPOS` no `infra/.env` (vazio: não processa nada).
