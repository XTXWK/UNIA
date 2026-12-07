# Worker (Python)

Consome a tabela `jobs` do Postgres (contrato em `docs/spec/jobs.md`), processa e grava `result`. Não decide permissão nem nota final.

## Versão do Python: 3.12
O ambiente local de desenvolvimento usa 3.12 e o `Dockerfile` usa `python:3.12-slim` (antes era 3.13, só um espaço reservado). Escolhemos 3.12 porque é o Python instalado onde os testes rodam e todas as dependências o suportam (suporte de segurança até 10/2028). Mudar a imagem é uma linha; mudar o Python de cada máquina dá mais trabalho. O CI usa a mesma versão (`actions/setup-python`, `3.12`), e o `pyproject.toml` limita a `>=3.12,<3.13`.

## Dependências
Gerenciador: `pip` com `requirements.txt` (execução) e `requirements-dev.txt` (testes e lint), todas com versão exata e hash sha256, inclusive as transitivas. Instale com `pip install --require-hashes --no-deps -r requirements-dev.txt` e confira com `pip check` (assim no Dockerfile e no CI). Para mudar uma versão, edite a linha e rode `python scripts/fixar_hashes.py requirements.txt requirements-dev.txt`, que busca os hashes no PyPI. Diretas e por quê:

| Pacote | Versão | Por quê |
| --- | --- | --- |
| `psycopg[binary]` | 3.3.9 | Driver do Postgres. A fila usa `FOR UPDATE SKIP LOCKED` e o token de posse em SQL puro; sem ORM. O `binary` traz a libpq, então a imagem slim não compila nada. |
| `pydantic` | 2.14.4 | Validar payload e result contra esquema (pedido no `worker/CLAUDE.md`), com mensagens que citam só os campos. |
| `openai` | 3.65.0 | SDK pedido no `CLAUDE.md` para falar com o OpenRouter (URL base trocada). Traz `httpx2`/`httpcore2` (do projeto `pydantic/httpx2`, conferido no `pyproject.toml` oficial do `openai-python`), `anyio`, `jiter`, `sniffio` e `truststore`, todos fixados. Fica atrás da interface `ClienteLLM` (B3). |
| `boto3` | 1.44.19 | Ler os materiais do S3/MinIO (B4), atrás da interface `Armazenamento`. Cliente S3 padrão e mantido pela AWS; traz `botocore`, `s3transfer`, `jmespath`, `python-dateutil`, `six` e `urllib3`. |
| `pypdf` | 7.2.0 | Texto de PDF (B4). Puro Python e sem dependências. DOCX, PPTX e XLSX são lidos com `zipfile` + `xml.etree` da biblioteca padrão (XML com DTD é recusado, com teto de tamanho descompactado). |
| `pytest` (dev) | 9.2.0 | Testes. |
| `ruff` (dev) | 0.17.6 | Lint e formatação. |

## Rodar
```sh
cd worker
python -m venv .venv
.venv/Scripts/python -m pip install -r requirements-dev.txt   # Linux/macOS: .venv/bin/
.venv/Scripts/ruff check . && .venv/Scripts/ruff format --check .
TEST_DATABASE_URL='postgres://rubrica:troque-me-dev@127.0.0.1:5432/rubrica?sslmode=disable' .venv/Scripts/python -m pytest
```
Os testes de integração criam um banco descartável por teste e aplicam `api/internal/migrate/migrations/0001_jobs.sql`; sem `TEST_DATABASE_URL`, são pulados.

## Configuração (variáveis de ambiente)
| Variável | Padrão | O que é |
| --- | --- | --- |
| `DATABASE_URL` | obrigatória | Postgres. Nunca vai ao log. |
| `WORKER_TIPOS` | vazio | Tipos processados, separados por vírgula. Vazio: o worker sobe e não processa nada. |
| `WORKER_TIPOS_TESTE` | | `1` libera o tipo `teste_eco` (só testes). |
| `WORKER_POSSE_SEGUNDOS` | 600 | Prazo da posse; precisa passar da duração máxima de um job. |
| `WORKER_INTERVALO_SEGUNDOS` | 2 | Espera quando a fila está vazia. |
| `WORKER_ESPERA_BASE_SEGUNDOS` / `WORKER_ESPERA_MAX_SEGUNDOS` | 30 / 3600 | Espera exponencial entre tentativas. |
| `WORKER_ARQUIVO_BATIMENTO` | `/tmp/worker-batimento` na imagem | Arquivo tocado a cada volta do laço; `python -m worker.saude` é o healthcheck. |
| `LOG_LEVEL` | info | |

### IA (B3), exigida só quando `WORKER_TIPOS` tem um tipo que chama o modelo
| Variável | Padrão | O que é |
| --- | --- | --- |
| `OPENROUTER_API_KEY` | obrigatória | Chave do OpenRouter. Só por variável de ambiente, nunca no repositório nem em log. Vazia: o worker não sobe. O SDK nunca cai em `OPENAI_API_KEY` (a chave é passada explicitamente). |
| `OPENROUTER_MODEL` | obrigatório | `provedor/modelo`. Escolha um modelo com `structured_outputs` (filtro em https://openrouter.ai/models?supported_parameters=structured_outputs). O pedido vai com `provider.require_parameters = true`, então um provedor sem saída estruturada nunca é usado: sem nenhum, a chamada falha em vez de ignorar o esquema. |
| `OPENROUTER_BASE_URL` | `https://openrouter.ai/api/v1` | Só https. |
| `OPENROUTER_TEMPERATURA` | 0.2 | 0 a 2. |
| `OPENROUTER_MAX_TOKENS` | 4000 | Resposta cortada pelo limite vira erro retentável. |
| `OPENROUTER_TIMEOUT_SEGUNDOS` | 120 | Por operação HTTP. O SDK não tenta de novo sozinho (quem tenta é a fila). `WORKER_POSSE_SEGUNDOS` precisa passar de 2 × timeout + 30 s. |

Proteções do cliente: não segue redirecionamento (3xx é erro permanente), ignora `HTTPS_PROXY`/`SSL_CERT_FILE` e as variáveis `OPENAI_*` do ambiente (inclusive `OPENAI_ORG_ID`/`OPENAI_PROJECT_ID`, que virariam cabeçalhos), e os loggers do SDK e do cliente HTTP ficam sempre em WARNING ou acima, mesmo com `LOG_LEVEL=debug` ou `OPENAI_LOG=debug` (em DEBUG eles registrariam o pedido inteiro). Erros 400/401/403/404/413/422 são permanentes; 402/408/429/5xx e falha de rede, retentáveis.

A resposta do modelo é sempre validada com pydantic antes de virar resultado; fora do esquema, é erro retentável (`ErroRespostaInvalida`), nunca dado ruim. Modelo (o que o provedor diz ter usado) e versão do prompt vão no log de cada chamada e na `RespostaIA`, para o job gravar no resultado (regra 8).

### Materiais e rascunho (B4), exigidos quando `WORKER_TIPOS` tem `draft_exam`
| Variável | Padrão | O que é |
| --- | --- | --- |
| `S3_ENDPOINT` | obrigatória | `host:porta`, sem esquema. |
| `S3_BUCKET` | obrigatória | Bucket dos materiais. |
| `S3_ACCESS_KEY` / `S3_SECRET_KEY` | obrigatórias | Credencial **do worker**, só `GetObject` em `materiais/*` (no Compose de dev, criada pelo serviço `minio-init` a partir de `WORKER_S3_*`). Nunca a da API. |
| `S3_USE_SSL` | false | `true` fora do dev. |
| `PROVA_MAX_QUESTOES` / `PROVA_MAX_ALTERNATIVAS` / `PROVA_MAX_PONTOS` | 50 / 5 / 100 | Os mesmos tetos da API. |
| `MATERIAL_MAX_BYTES` | 20971520 | Bytes lidos por material (como na API). |
| `DRAFT_MAX_CARACTERES` | 60000 | Caracteres de material enviados ao modelo, somando todos. |

Configuração inválida: o worker sai com código 2 e diz qual variável está errada.
