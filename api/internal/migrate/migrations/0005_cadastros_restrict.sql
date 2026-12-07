-- A3b (revisão de segurança): nada some em cascata. Remover turma ou disciplina com
-- vínculos passa a ser recusado pelo banco, por qualquer caminho, como já é com alunos.
-- Também limita no banco o nome de turma e disciplina (o mesmo limite da API).

ALTER TABLE vinculos
    DROP CONSTRAINT vinculos_turma_id_fkey,
    DROP CONSTRAINT vinculos_disciplina_id_fkey,
    ADD CONSTRAINT vinculos_turma_id_fkey FOREIGN KEY (turma_id)
        REFERENCES turmas (id) ON DELETE RESTRICT,
    ADD CONSTRAINT vinculos_disciplina_id_fkey FOREIGN KEY (disciplina_id)
        REFERENCES disciplinas (id) ON DELETE RESTRICT;

ALTER TABLE turmas
    ADD CONSTRAINT turmas_nome_check CHECK (char_length(nome) BETWEEN 1 AND 120);

ALTER TABLE disciplinas
    ADD CONSTRAINT disciplinas_nome_check CHECK (char_length(nome) BETWEEN 1 AND 120);
