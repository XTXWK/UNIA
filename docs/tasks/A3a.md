# A3a — Papéis, modelo de vínculos e política central de autorização

Dono: Dev A | Depende de: A2 | Requisitos: RF06

## Objetivo
Papéis Professor e Administrador, a estrutura de dados dos vínculos (turma, disciplina, professor) e uma política central que toda rota usa.

## Modelo (decidido pela dupla)
- Turma = grupo de alunos. Disciplina existe à parte.
- Vínculo = "este professor leciona esta disciplina nesta turma".
- Um professor pode ter várias turmas e várias disciplinas. Cada combinação turma + disciplina tem um professor só (nunca dois).
- Quem cadastra vínculos é o Administrador (tarefa A3b).

## Critérios de pronto (viram testes antes da implementação)
- toda rota passa pela política; rota sem política falha no teste
- teste de matriz: cada papel x cada recurso, permitido e negado (os vínculos de teste entram por fixture, pois o cadastro vem na A3b)
- Administrador não alcança conteúdo de prova por nenhum caminho
- professor não acessa dado de turma ou disciplina a que não está vinculado
- nega por padrão

## Restrições e fora do escopo
- Cadastros de turma, disciplina, aluno e vínculo ficam para A3b
- Rode o subagente security-reviewer antes do PR

## Prompt para colar no Claude Code
Leia CLAUDE.md, a pasta CLAUDE.md da sua área e docs/tasks/A3a.md. Entre em modo de plano e proponha o plano, incluindo as dúvidas que encontrar. Espere minha aprovação. Depois escreva primeiro os testes dos critérios de pronto, implemente até passarem e abra um PR pequeno com a descrição dos critérios atendidos.
