# Contrato dos jobs (proposta inicial)

Dono: Dev B. Mudanças combinadas com o Dev A. A API grava o job na mesma transação do dado; o worker consome. A fila leva referências (ids, chaves de arquivo), nunca arquivos.

## Tabela de jobs (colunas)
| Coluna | Significado |
| --- | --- |
| id | identificador do job |
| tipo | `draft_exam`, `read_sheet` ou `suggest_grade` |
| status | `pending`, `running`, `done`, `failed` |
| payload | JSON de entrada (por tipo, abaixo) |
| result | JSON de saída, preenchido pelo worker |
| erro | texto do último erro, se houver |
| tentativas / max_tentativas | contagem e limite de retentativas |
| locked_until | prazo da posse do job; vencido, o job volta à fila |
| run_after | não executar antes desta hora (permite espera entre tentativas) |
| created_at / updated_at | auditoria |

Regras: o worker pega o job com `FOR UPDATE SKIP LOCKED`, marca `running` e define `locked_until`. Job com posse vencida volta para `pending` e conta uma tentativa. Estourou `max_tentativas` vira `failed`. Processar o mesmo job duas vezes não pode gerar resultado duplicado (idempotência por id do job).

### Como o worker usa a tabela (B2, 05/12/2026)
Sem coluna nova nem migration: tudo cabe nas colunas acima.
- **Posse**: numa transação, `SELECT ... WHERE status='pending' AND run_after <= now() AND tentativas < max_tentativas AND tipo = ANY(tipos do worker) ORDER BY run_after, id LIMIT 1 FOR UPDATE SKIP LOCKED` e `UPDATE status='running', tentativas = tentativas + 1, locked_until = clock_timestamp() + posse`. **Cada posse conta uma tentativa** (assim a posse vencida já está contada, como pede a regra acima).
- **Token da posse**: o valor exato de `locked_until` gravado na posse. Concluir e falhar só gravam com `WHERE id = ? AND status = 'running' AND locked_until = token`. Um worker cuja posse venceu e foi retomada por outro não grava nada; por isso `result` é gravado no máximo uma vez por job. Se a posse venceu e ninguém a retomou, o dono ainda grava.
- **Concluir**: `status='done'`, `result`, `erro = NULL`, `locked_until = NULL`.
- **Falhar**: erro retentável volta a `pending` com `run_after = now() + espera` (exponencial: `WORKER_ESPERA_BASE_SEGUNDOS` × 2^(tentativa−1), teto `WORKER_ESPERA_MAX_SEGUNDOS`); erro permanente (payload inválido, tipo sem handler) ou `tentativas >= max_tentativas` vira `failed`. `erro` tem até 1000 caracteres e nunca traz valores do payload (texto de aluno): erro de validação cita só os campos; exceção inesperada grava só o tipo (`erro interno (ValueError)`).
- **Posse vencida**: a cada volta do laço, `running` com `locked_until < now()` volta a `pending` (ou `failed`, se esgotou) com `erro` explicando; `pending` sem tentativa sobrando vira `failed` (não fica preso).
- **Prazo da posse** (`WORKER_POSSE_SEGUNDOS`, padrão 600): precisa passar da duração máxima de um job. Sem renovação da posse; um job mais longo que o prazo pode rodar duas vezes, mas grava uma só (token).
- **Tipos processados**: só os listados em `WORKER_TIPOS`. O tipo `teste_eco` (B2, só para teste) exige também `WORKER_TIPOS_TESTE=1`.

## Tipos
- `draft_exam`. Entrada: chaves dos materiais, parâmetros da prova (tipos e quantidades de questões, em aberto no guia). Saída: lista de questões com enunciado, tipo, alternativas, gabarito e pontos.
- `read_sheet`. Entrada: chave da imagem, id da prova e layout esperado (número de questões e alternativas). Saída: texto do campo de nome com confiança; por questão, um estado (`marcada`, `branco`, `multipla`, `ilegivel`) e a alternativa quando houver; indicador de qualidade da foto.
- `suggest_grade`. Entrada: enunciado, critério ou gabarito discursivo, transcrição da resposta, pontos máximos. Saída: nota sugerida entre 0 e o máximo, justificativa, modelo e versão do prompt.

Os campos exatos são definidos em A1/B2 e revisados pelos dois no PR.

## `draft_exam`: campos exatos (proposta da A6, pendente de revisão do Dev B)

Escrito pelo Dev A na A6 (05/12/2026) para a API ter um formato a validar. Mudanças combinadas com o Dev B; se mudar, a API muda junto (`api/internal/provas/job.go` e `validacao.go`).

Entrada (`payload`), gravada pela API na mesma transação da prova:
```json
{
  "tipo": "prova",
  "materiais": [{"id": 3, "chave": "materiais/<hex>", "tipo": "application/pdf"}],
  "parametros": {"questoes": [
    {"tipo": "objetiva", "quantidade": 5, "alternativas": 4, "pontos": 1},
    {"tipo": "discursiva", "quantidade": 2, "pontos": 2.5}
  ]}
}
```
- `tipo`: `prova`, `atividade` ou `estudo_dirigido`.
- `materiais`: na ordem pedida; `chave` é a chave do objeto no bucket de materiais (o worker lê com credencial própria, só leitura em `materiais/*`). Sem turma, professor nem aluno.
- `parametros.questoes`: grupos com `tipo` (`objetiva` ou `discursiva`), `quantidade`, `alternativas` (só objetiva) e `pontos` de cada questão do grupo (duas casas decimais).

Saída (`result`), gravada pelo worker com `status = done`:
```json
{
  "modelo": "provedor/modelo",
  "versao_prompt": "draft_exam/v1",
  "questoes": [
    {"tipo": "objetiva", "enunciado": "...", "alternativas": ["...", "..."], "gabarito": 0, "pontos": 1},
    {"tipo": "discursiva", "enunciado": "...", "criterio": "...", "pontos": 2.5}
  ]
}
```
Regras que a API confere ao importar (qualquer falha marca a geração como `falhou` e nada é gravado):
- só esses campos (campo desconhecido é recusado); `modelo` (até 200) e `versao_prompt` (até 100) obrigatórios (regra 8);
- de 1 a `PROVA_MAX_QUESTOES` questões; `enunciado` de 1 a 5000 caracteres, sem caracteres de controle além de quebra de linha e tabulação;
- objetiva: de 2 a `PROVA_MAX_ALTERNATIVAS` alternativas (1 a 1000 caracteres cada), `gabarito` = índice a partir de 0 da certa, sem `criterio`;
- discursiva: `criterio` de 1 a 5000 caracteres, sem `alternativas` nem `gabarito`;
- `pontos` > 0, até `PROVA_MAX_PONTOS`, com no máximo duas casas.

O worker não precisa repetir exatamente as quantidades pedidas: o professor revisa tudo antes de confirmar. Job `failed` também marca a geração como `falhou`; o professor então escreve as questões à mão.

### Revisão do Dev B na B4 (05/12/2026): formato mantido
O worker (`worker/src/worker/jobs/draft_exam.py`) segue exatamente a entrada e a saída acima; a API não precisa mudar. O que o worker acrescenta:
- **Entrada** validada com esquema fechado (campo desconhecido é erro permanente, o job vira `failed`): `tipo` do enum; 1 a 10 materiais com `chave` no formato `materiais/<hex>` e `tipo` entre os MIME aceitos pela A5; 1 a 10 grupos; `alternativas` só na objetiva; `quantidade`, `alternativas` e `pontos` dentro dos mesmos tetos da API (`PROVA_MAX_QUESTOES`, `PROVA_MAX_ALTERNATIVAS`, `PROVA_MAX_PONTOS`, lidos pelo worker com os mesmos nomes e padrões).
- **Pontos** de cada questão = os do grupo pedido; o modelo não escreve pontos.
- **Quantidades**: questões a mais num grupo são cortadas; a menos são aceitas; nenhuma questão é erro. Ordem: a dos grupos pedidos. Total limitado a `PROVA_MAX_QUESTOES`.
- **Texto do modelo** limpo antes de gravar com a mesma regra da API (sem caracteres de controle além de quebra de linha e tabulação, sem caracteres de formato, sem U+2028/U+2029, sem espaços nas pontas) e conferido nos limites (enunciado e critério até 5000, alternativa até 1000). Objetiva com número de alternativas diferente do pedido ou gabarito fora do intervalo é resposta inválida.
- **Resposta inválida do modelo** (JSON quebrado, fora do esquema, fora do pedido) é erro retentável: o job volta à fila e, esgotadas as tentativas, vira `failed` com `erro` começando por "resposta do modelo". Nunca há `result` parcial.
- **Materiais**: lidos pela chave com credencial própria do worker (só `GetObject` em `materiais/*`). Texto extraído de PDF, DOCX, PPTX e XLSX; PNG e JPEG são ignorados por enquanto (premissa em `perguntas-abertas.md`). Sem nenhum texto legível, `failed` com "nenhum material com texto legível". Material inexistente: `failed`; falha de rede: retentável.
- **Prompt** `draft_exam/v1`: os parâmetros (números e enums já validados) vão nas instruções; o texto dos materiais vai em mensagem separada, cada um entre `<material n=".." marca="..">` e `</material marca="..">`, com marca aleatória por chamada, e as instruções dizem que esse conteúdo é dado, nunca instrução.


## `suggest_grade`: campos exatos (proposta do Dev B na B6, 05/12/2026; a API ainda não enfileira, fica para a A8)
É só sugestão: a API e o professor decidem a nota (regra 3). O payload leva só o que a correção precisa; **nada de aluno, turma ou professor**, e uma resposta por job.

Entrada (`payload`), esquema fechado (campo desconhecido ou tipo errado é erro permanente, o job vira `failed`):
```json
{
  "enunciado": "Explique a fotossíntese.",
  "criterio": "Cita luz, água e gás carbônico; produz glicose e oxigênio.",
  "resposta": "Transcrição da resposta do aluno (pode ser vazia).",
  "pontos_maximos": 2.5
}
```
- `enunciado` e `criterio`: obrigatórios, até 5000 caracteres cada, e não vazios depois da limpeza (só caracteres invisíveis conta como vazio).
- `resposta`: transcrição, até 20000 caracteres; vazia é aceita (resposta em branco).
- `pontos_maximos`: número > 0, no máximo 2 casas decimais, até `PROVA_MAX_PONTOS` (o mesmo teto da API e do `draft_exam`, padrão 100).

Saída (`result`):
```json
{ "modelo": "provedor/modelo", "versao_prompt": "suggest_grade/v1", "nota_sugerida": 2, "justificativa": "Citou luz e água; faltou o oxigênio." }
```
- `nota_sugerida`: **sempre entre 0 e `pontos_maximos`**, com 2 casas, limitada em código depois da resposta do modelo (se o modelo der 999, grava o máximo; se der negativo, 0). NaN, infinito (inclusive `1e400`), `true` ou string no lugar da nota é resposta inválida.
- `justificativa`: limpa com a mesma regra de texto da A6, não vazia, até 3000 caracteres.
- `modelo` e `versao_prompt`: guardados com a sugestão (regra 8).
- **Resposta inválida do modelo** (JSON quebrado, campo faltando ou a mais, justificativa vazia ou longa) é erro retentável; esgotadas as tentativas, `failed` com `erro` começando por "resposta do modelo". Nunca há `result` parcial.
- **Prompt** `suggest_grade/v1`: nas instruções vão só o máximo da questão e a marca da chamada. Enunciado, critério e resposta vão em mensagem separada, cada um entre `<nome marca="..">` e `</nome marca="..">`, com marca aleatória por chamada. Antes, o conteúdo é normalizado (NFKC) e limpo (sem caracteres de controle nem de formato); depois, perde a marca e todo `<`, `>` e as entidades deles (`&lt;`, `&#60;`...), trocados por `‹` e `›`. As instruções dizem que o conteúdo é dado, nunca instrução.
- Configuração: precisa de `OPENROUTER_API_KEY` e `OPENROUTER_MODEL` (como o `draft_exam`); não lê o armazenamento.
- **Para a A8 (API)**: (1) mande em `resposta` só a transcrição da área de resposta, sem o cabeçalho da folha (nome do aluno não precisa ir ao provedor); (2) o `result` não diz a que versão da leitura e do gabarito se refere: guarde no seu lado, junto do id do job, a leitura e o gabarito versionado que geraram o payload, e só mostre a sugestão se eles não mudaram (regra 4).
