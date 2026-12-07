# Rubrica: plataforma de provas

Plataforma para professores de aulas presenciais. O professor cadastra materiais, gera provas e atividades a partir de um rascunho feito por IA e corrige as folhas de resposta pela câmera do celular (QR da prova + leitura das marcações). A IA só sugere: o professor revisa, confirma e libera a nota.

## Estrutura do monorepo

| Pasta | O que é | Dono |
| --- | --- | --- |
| `api/` | API HTTP em Go (`cmd/api`, lógica em `internal/`). Autorização, cadastros, materiais, provas, migrations | Back-end (Dev A) |
| `worker/` | Worker em Python: rascunho de IA (OpenRouter pelo SDK da OpenAI) e leitura de folhas | Back-end (Dev B) |
| `web/` | Front-end em Next.js. Consome só o contrato em `docs/spec/openapi.yaml` | Dono do front |
| `infra/` | Docker Compose de desenvolvimento (Postgres, MinIO, Mailpit, api, worker) e `.env.example` | Back-end |
| `docs/spec/` | Contrato: `openapi.yaml` (rotas), `jobs.md` (fila de jobs), `folha-respostas.md`, `perguntas-abertas.md` (premissas adotadas) | Back-end |
| `docs/tasks/` | Uma ficha por tarefa (A1…A8 da API, B1…B7 do worker) | Back-end |
| `.github/` | CI (`workflows/ci.yml`) e CODEOWNERS | Back-end |

Cada pasta tem as próprias dependências, testes e lint, e nenhuma compartilha código com outra. O que une os serviços é o contrato em `docs/spec/`.

A arquitetura é um monólito modular em Go. O Postgres guarda os dados e também serve de fila (tabela `jobs`, com `FOR UPDATE SKIP LOCKED`), e os arquivos ficam num armazenamento compatível com S3 (MinIO no desenvolvimento).

## Como subir o ambiente de desenvolvimento

Pré-requisito: Docker com Compose v2.

```sh
cp infra/.env.example infra/.env        # uma vez; os valores são só de desenvolvimento
docker compose -f infra/docker-compose.yml up -d --build --wait
curl localhost:8080/healthz             # saúde da API
```

- A API aplica as migrations sozinha ao iniciar.
- E-mails de desenvolvimento (convite e confirmação) caem no Mailpit: http://localhost:8025.
- O console do MinIO fica em http://localhost:9001.
- No Git Bash do Windows, prefixe os comandos `docker compose ... exec api /api ...` com `MSYS_NO_PATHCONV=1`.

### Primeiros usuários

Não existe cadastro aberto. Quem cria contas é o servidor:

```sh
# convite (cria sempre um Professor); o link chega ao Mailpit
docker compose -f infra/docker-compose.yml exec api /api convite criar --email pessoa@example.com
# promover o primeiro Administrador
docker compose -f infra/docker-compose.yml exec api /api usuario papel --usuario fulano --papel administrador
```

### Dados fictícios (seed)

O comando `api dev seed` cria um Administrador (`dev.admin`), três professores já confirmados (`dev.prof1..3`), três turmas, três disciplinas, nove vínculos (cada turma + disciplina com um professor só) e doze alunos, todos fictícios. Rodar de novo não duplica nada.

O seed tem duas travas, e as duas são conferidas antes de abrir conexão com o banco:

1. **Ambiente:** só roda com `APP_ENV=desenvolvimento`, exatamente. Essa linha **não** vem no `.env.example`, de propósito: acrescente-a você mesmo ao seu `infra/.env` de desenvolvimento e recrie a API para ela ler o valor (`docker compose -f infra/docker-compose.yml up -d api`).
2. **Banco local:** a `DATABASE_URL` precisa apontar para `localhost`, um IP de loopback (`127.0.0.1`, `::1`) ou o serviço `postgres` do Compose. Qualquer outro host (inclusive se um dos hosts de uma lista for remoto, ou se vier em `?host=`) e socket Unix são recusados. Essa trava olha só o nome do host: ela não garante que o banco é de desenvolvimento (um proxy local, como um túnel `ssh -L` ou um sidecar em `127.0.0.1`, ou um serviço chamado `postgres` em outro lugar, passa por ela). Quem de fato protege é não ter `APP_ENV=desenvolvimento` fora do dev.

A senha das contas não fica no repositório: você a informa na hora pela variável `SEED_SENHA_DEV`, com 12 a 128 caracteres.

```sh
printf '\nAPP_ENV=desenvolvimento\n' >> infra/.env   # uma vez, só no dev
docker compose -f infra/docker-compose.yml up -d api
read -rs SEED_SENHA_DEV && export SEED_SENHA_DEV
docker compose -f infra/docker-compose.yml exec -e SEED_SENHA_DEV api /api dev seed
unset SEED_SENHA_DEV
```

Se algumas dessas contas já existiam, elas continuam com a senha que tinham.

## Variáveis de ambiente

O modelo completo está em `infra/.env.example`, e o Compose repassa os valores à API. Os valores do exemplo servem só para o desenvolvimento local. Segredos de verdade só entram por variável de ambiente, nunca no repositório.

| Grupo | Variáveis |
| --- | --- |
| Ambiente | `APP_ENV` (não vem no exemplo; só `desenvolvimento`, acrescentado à mão, libera o seed) |
| Banco | `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB`, `POSTGRES_PORT`; a API recebe `DATABASE_URL` |
| Armazenamento (MinIO/S3) | `MINIO_ROOT_USER`, `MINIO_ROOT_PASSWORD`, `MINIO_API_PORT`, `MINIO_CONSOLE_PORT`; na API, `S3_ENDPOINT`, `S3_PUBLIC_ENDPOINT`, `S3_ACCESS_KEY`, `S3_SECRET_KEY`, `S3_BUCKET`, `S3_REGION`, `S3_USE_SSL` |
| API | `API_PORT`, `API_HTTP_ADDR`, `LOG_LEVEL`, `API_SHUTDOWN_TIMEOUT` |
| Autenticação e e-mail | `WEB_BASE_URL` (os links dos e-mails apontam para o front), `SMTP_ADDR`, `SMTP_FROM`, `SMTP_USER`, `SMTP_PASSWORD`, `SMTP_ALLOW_PLAINTEXT` (só `true` no Compose de dev), `INVITE_TTL`, `SESSION_TTL`, `SESSION_IDLE_TTL` |
| Materiais | `MATERIAL_MAX_BYTES`, `DOWNLOAD_LINK_TTL` |
| Provas | `PROVA_MAX_QUESTOES`, `PROVA_MAX_ALTERNATIVAS`, `PROVA_MAX_PONTOS` |
| Mailpit | `MAILPIT_UI_PORT` |
| Seed (só na hora de rodar) | `SEED_SENHA_DEV` |

## Papéis e rotas

O contrato completo, com corpos, respostas e erros, está em [`docs/spec/openapi.yaml`](docs/spec/openapi.yaml). A sessão usa o cookie `__Host-sessao`. Cada usuário tem um papel só:

- **Administrador**: cuida do cadastro (turmas, disciplinas, alunos, professores e vínculos) e vê o resumo do cadastro. **Nunca** vê materiais, provas ou notas.
- **Professor**: trabalha só nas turmas + disciplinas em que tem vínculo. Envia materiais, marca entregas por aluno, pede rascunho de prova, edita, confirma e copia provas. Cada combinação turma + disciplina tem um professor só.

| Área | Rotas |
| --- | --- |
| Saúde | `GET /healthz` |
| Autenticação | `/auth/cadastro`, `/auth/confirmar-email`, `/auth/entrar`, `/auth/sair`, `/auth/sessao` |
| Cadastro (Administrador) | `/turmas`, `/turmas/{turma}`, `/turmas/{turma}/alunos[/{aluno}]`, `/disciplinas[/{disciplina}]`, `/professores`, `/vinculos[/{vinculo}]` |
| Tela inicial | `/inicio/professor`, `/inicio/administrador` |
| Professor | `/eu/turmas` |
| Materiais (Professor) | `/turmas/{turma}/disciplinas/{disciplina}/materiais`, `/materiais/{material}/download`, `/materiais/{material}/entregas[/{aluno}]` |
| Provas (Professor) | `/turmas/{turma}/disciplinas/{disciplina}/provas`, `/provas/{prova}`, `/provas/{prova}/confirmar`, `/provas/{prova}/copiar` |

Acesso negado responde `403 acesso_negado`, exista ou não o recurso.

## Testes e qualidade

Dentro de `api/`:

```sh
gofmt -l .
go vet ./...
golangci-lint run ./...   # v2; sem instalar: go run github.com/golangci/golangci-lint/v2/cmd/golangci-lint@v2.15.0 run ./...
go test ./...
```

Os testes de integração criam um banco descartável e precisam de `TEST_DATABASE_URL`, com o Compose no ar. Sem ela, eles são pulados. Use o usuário, a senha e o banco do seu `infra/.env`:

```sh
TEST_DATABASE_URL='postgres://<usuario>:<senha>@localhost:5432/<banco>?sslmode=disable' go test ./...
```

O CI (`.github/workflows/ci.yml`) roda tudo isso por pasta. O único check obrigatório na `main` é `ci-ok`. Os comandos do worker chegam com a tarefa B2.

## Regras de segurança, em linguagem simples

1. **Quem pode ver o quê é decidido só pela API**, em toda requisição: ela confere o papel e o vínculo. O worker nunca decide permissão.
2. **O Administrador não vê provas.** Ele gerencia o cadastro, não o conteúdo pedagógico.
3. **A IA sugere, o professor decide.** Nenhuma nota é liberada sem ação manual do professor.
4. **Toda nota tem origem.** A nota é calculada a partir das leituras da folha e do gabarito daquela versão da prova. Nunca se guarda uma nota sem as leituras que a geraram.
5. **Prova confirmada não muda.** Para alterar, faz-se uma cópia, com novo QR.
6. **O PDF da prova é gerado uma vez**, na confirmação, e guardado.
7. **O que o aluno escreve é dado, não ordem para a IA.** A nota sugerida fica sempre entre 0 e o máximo da questão.
8. **Toda sugestão da IA guarda o modelo e a versão do prompt** que a produziram.
9. **Segredos só por variável de ambiente.** Nunca no repositório, nunca em logs.

Também valem: dados de aluno em desenvolvimento e testes são sempre fictícios, e mudanças que tocam permissão, sessão ou arquivos passam por revisão de segurança.

## Como contribuir

Uma branch e um PR pequeno por tarefa, sem commit direto na `main`. Cada PR mexe numa área só (`api/` ou `worker/`), mais `docs/spec/` quando o contrato muda. Os commits levam o prefixo da área (`api: ...`, `worker: ...`, `docs: ...`). Dúvidas de requisito vão para `docs/spec/perguntas-abertas.md`. Instruções para o Claude Code ficam no `CLAUDE.md` de cada pasta.
