# Começar aqui

Atribuição assumida: Vitório = Dev A (Go), Vitor = Dev B (Python). Se trocarem, nada muda além do nome.

## Passo a passo do Dev A (uma vez)
1. Crie o repositório no GitHub e adicione o Vitor como colaborador.
2. Copie o conteúdo deste pacote para a raiz do repositório (CLAUDE.md, .claude/, .github/, api/, worker/, web/, infra/, docs/). O GitHub já criou um `.gitignore` de Go: mantenha-o e cole nele o conteúdo de `.gitignore.adicionar`, depois apague esse arquivo. Faça o primeiro commit na main.
3. Proteja a main: PR obrigatório, 1 aprovação, sem push direto. Depois que o CI da A1 existir, exija só o check `ci-ok`.
4. Edite `.github/CODEOWNERS` com os usuários reais do GitHub (você, o Vitor e quem faz o front).
5. Combine com o dono do front: ele trabalha só em `web/`, na própria branch e PR. Ele pode usar o repositório desde já; o contrato dele é `docs/spec/openapi.yaml`.
6. Envie ao Vitor o repositório e as fichas B1 e B2.

## Como o monorepo funciona
- Uma pasta por serviço (`api/`, `worker/`, `web/`), cada uma com as próprias dependências, testes e lint. Nada de código compartilhado entre elas; o que as une é `docs/spec/`.
- O CI roda só o job da pasta que mudou. Um PR mexe em uma pasta de código só, mais `docs/spec/` se o contrato mudou.
- Todo mundo usa a mesma `main`. Cada tarefa tem a sua branch e o seu worktree, então Claude Code de cada dev não pisa no do outro.
- Se o front-end precisar de algo do back, o pedido vira mudança em `docs/spec/openapi.yaml`, não código copiado.

## Fluxo diário de cada dev
1. `git pull` da main. Crie um worktree por tarefa, para o Claude Code de um não mexer na pasta do outro:
   `git worktree add ../rubrica-A3a -b a3a-papeis`
2. Abra o Claude Code dentro desse worktree.
3. Cole o prompt do fim da ficha da tarefa (cada ficha em docs/tasks/ tem o seu).
4. Leia o plano antes de aprovar. Nas tarefas A2, A3a, A3b, A5, A6 e A8 peça também a revisão do subagente security-reviewer.
5. Abra o PR pequeno; o outro dev revisa. Quando entrar na main, `git worktree remove` do worktree.

## Ordem e paralelismo
| Etapa | Dev A (Vitório) | Dev B (Vitor) |
| --- | --- | --- |
| 1 | A1 (fazer merge o quanto antes) | B1, o spike de OMR, que não depende de nada |
| 2 | A2, depois A3a | B2 (precisa do merge do A1), depois B3 |
| 3 | A3b, depois A4 e A5 | B4, depois B5 e B6 |
| 4 | A6, depois A7 (precisa do layout fechado no B1) | B7 |
| 5 | A8 (precisa de A3b, B5 e B6) | revisão cruzada e ajustes |

Fotos: antes do B1, tirem 3 a 4 fotos de folha de resposta preenchida à mão com celular, em condições diferentes.

## Pontos de encontro (combinem por conversa, não por PR)
- fim da etapa 1: revisem juntos docs/spec/jobs.md
- antes do A7: fechem docs/spec/folha-respostas.md e a escolha da biblioteca de PDF
- antes do A6: confirmem formatos de prova (perguntas abertas)

## Se o Claude Code errar
Não discuta no mesmo chat por muito tempo. Volte ao plano, corrija a ficha da tarefa (critérios, restrições) e peça de novo em uma conversa limpa.
