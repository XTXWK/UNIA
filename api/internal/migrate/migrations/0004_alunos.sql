-- A3b: alunos da turma. Só o que a correção precisa: nome e identificador na turma
-- (ex.: número de chamada). Dados de desenvolvimento e teste são sempre fictícios.

CREATE TABLE alunos (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- RESTRICT: remover turma com alunos é recusado, nada some em cascata.
    turma_id      bigint      NOT NULL REFERENCES turmas (id) ON DELETE RESTRICT,
    nome          text        NOT NULL CHECK (char_length(nome) BETWEEN 1 AND 120),
    identificador text        NOT NULL CHECK (char_length(identificador) BETWEEN 1 AND 32),
    criado_em     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT alunos_turma_identificador_key UNIQUE (turma_id, identificador)
);
