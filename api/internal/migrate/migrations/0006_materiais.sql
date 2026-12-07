-- A5: materiais de aula de uma turma + disciplina e acompanhamento de entrega por aluno.
-- O arquivo fica no armazenamento S3; aqui só os metadados e a chave do objeto.

-- Permite a FK composta de material_entregas: o aluno precisa ser da turma do material.
ALTER TABLE alunos ADD CONSTRAINT alunos_id_turma_key UNIQUE (id, turma_id);

CREATE TABLE materiais (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- O material pertence à turma + disciplina, não ao professor: quem tem o vínculo
    -- exato o vê. RESTRICT: remover turma ou disciplina com material é recusado.
    turma_id      bigint      NOT NULL REFERENCES turmas (id) ON DELETE RESTRICT,
    disciplina_id bigint      NOT NULL REFERENCES disciplinas (id) ON DELETE RESTRICT,
    -- Quem enviou (auditoria); nunca sai na resposta.
    enviado_por   bigint      NOT NULL REFERENCES usuarios (id) ON DELETE RESTRICT,
    titulo        text        NOT NULL CHECK (char_length(titulo) BETWEEN 1 AND 200),
    nome_arquivo  text        NOT NULL CHECK (char_length(nome_arquivo) BETWEEN 1 AND 255),
    tipo          text        NOT NULL,
    tamanho       bigint      NOT NULL CHECK (tamanho > 0),
    -- Aleatória (materiais/<hex>), nunca derivada do nome do arquivo; nunca sai na resposta.
    chave_objeto  text        NOT NULL UNIQUE,
    criado_em     timestamptz NOT NULL DEFAULT now(),
    CONSTRAINT materiais_id_turma_key UNIQUE (id, turma_id)
);
CREATE INDEX materiais_turma_disciplina_idx ON materiais (turma_id, disciplina_id);

-- Entrega por aluno, marcada pelo professor. turma_id repete a turma do material e
-- do aluno, para o banco garantir que os dois são da mesma turma.
CREATE TABLE material_entregas (
    material_id bigint      NOT NULL,
    aluno_id    bigint      NOT NULL,
    turma_id    bigint      NOT NULL,
    entregue_em timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (material_id, aluno_id),
    CONSTRAINT material_entregas_material_fkey FOREIGN KEY (material_id, turma_id)
        REFERENCES materiais (id, turma_id) ON DELETE CASCADE,
    -- Remover o aluno apaga as entregas dele: entrega não é nota, e o Administrador
    -- (que remove alunos) não vê materiais para resolver um "em uso".
    CONSTRAINT material_entregas_aluno_fkey FOREIGN KEY (aluno_id, turma_id)
        REFERENCES alunos (id, turma_id) ON DELETE CASCADE
);
CREATE INDEX material_entregas_aluno_idx ON material_entregas (aluno_id);
