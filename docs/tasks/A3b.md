# A3b — Cadastros do Administrador: turmas, disciplinas, alunos e vínculos

Dono: Dev A | Depende de: A3a | Requisitos: RF06 (e cadastro de alunos, decidido pela dupla)

## Objetivo
O Administrador cadastra e mantém turmas, disciplinas, alunos e os vínculos entre professor, disciplina e turma. O cadastro de alunos fica no sistema (decisão da dupla).

## Critérios de pronto (viram testes antes da implementação)
- só o Administrador cria, altera e remove turmas, disciplinas, alunos e vínculos
- um vínculo (turma + disciplina) aceita um único professor; tentar um segundo é recusado
- um professor pode ter vários vínculos
- o professor consulta somente os alunos das turmas a que está vinculado
- o Administrador gerencia os cadastros, mas não vê conteúdo de prova
- remover vínculo tira o acesso do professor na próxima requisição
- importação em lote (CSV) de alunos é opcional; se entrar, valida e recusa linhas ruins sem aplicar parcialmente

## Restrições e fora do escopo
- Dados de aluno em desenvolvimento e testes: apenas fictícios (ver pergunta aberta sobre LGPD)
- Minimize os campos do aluno: só o que a correção precisa (nome e identificador na turma)
- Rode o security-reviewer antes do PR

## Prompt para colar no Claude Code
Leia CLAUDE.md, a pasta CLAUDE.md da sua área e docs/tasks/A3b.md. Entre em modo de plano e proponha o plano, incluindo as dúvidas que encontrar. Espere minha aprovação. Depois escreva primeiro os testes dos critérios de pronto, implemente até passarem e abra um PR pequeno com a descrição dos critérios atendidos.
