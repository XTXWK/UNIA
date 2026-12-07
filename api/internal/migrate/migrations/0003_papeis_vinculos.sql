-- A3a: papéis, turmas, disciplinas e vínculos (professor leciona disciplina na turma).
-- Os cadastros (rotas do Administrador) entram na A3b.

-- Papel único por usuário: quem chega por convite é professor.
ALTER TABLE usuarios
    ADD COLUMN papel text NOT NULL DEFAULT 'professor'
        CHECK (papel IN ('professor', 'administrador')),
    ADD CONSTRAINT usuarios_id_papel_key UNIQUE (id, papel);

CREATE TABLE turmas (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    nome      text        NOT NULL,
    criado_em timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE disciplinas (
    id        bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    nome      text        NOT NULL,
    criado_em timestamptz NOT NULL DEFAULT now()
);

-- A FK composta (professor_id, professor_papel) garante no banco que só professor
-- tem vínculo: o Administrador nunca chega a conteúdo de prova por um vínculo, e
-- promover a Administrador quem tem vínculo é recusado.
CREATE TABLE vinculos (
    id              bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    professor_id    bigint      NOT NULL,
    professor_papel text        NOT NULL DEFAULT 'professor' CHECK (professor_papel = 'professor'),
    turma_id        bigint      NOT NULL REFERENCES turmas (id) ON DELETE CASCADE,
    disciplina_id   bigint      NOT NULL REFERENCES disciplinas (id) ON DELETE CASCADE,
    criado_em       timestamptz NOT NULL DEFAULT now(),
    -- Cada turma + disciplina tem um professor só.
    CONSTRAINT vinculos_turma_disciplina_key UNIQUE (turma_id, disciplina_id),
    CONSTRAINT vinculos_professor_fkey FOREIGN KEY (professor_id, professor_papel)
        REFERENCES usuarios (id, papel) ON DELETE CASCADE
);
CREATE INDEX vinculos_professor_idx ON vinculos (professor_id);
