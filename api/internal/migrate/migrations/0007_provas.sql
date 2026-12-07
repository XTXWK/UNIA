-- A6: provas, atividades avaliativas e estudos dirigidos de uma turma + disciplina.
-- Rascunho pedido à IA (job draft_exam), editado pelo professor, confirmado
-- (imutável, regra 5) e copiado para editar com novo token de QR.

CREATE TABLE provas (
    id                bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    -- A prova pertence à turma + disciplina, como o material.
    turma_id          bigint      NOT NULL REFERENCES turmas (id) ON DELETE RESTRICT,
    disciplina_id     bigint      NOT NULL REFERENCES disciplinas (id) ON DELETE RESTRICT,
    -- Quem criou (auditoria); nunca sai na resposta.
    criado_por        bigint      NOT NULL REFERENCES usuarios (id) ON DELETE RESTRICT,
    -- Premissa: atividade e estudo dirigido seguem o fluxo da prova.
    tipo              text        NOT NULL CHECK (tipo IN ('prova', 'atividade', 'estudo_dirigido')),
    titulo            text        NOT NULL CHECK (char_length(titulo) BETWEEN 1 AND 200),
    status            text        NOT NULL DEFAULT 'rascunho' CHECK (status IN ('rascunho', 'confirmada')),
    geracao           text        NOT NULL CHECK (geracao IN ('pendente', 'concluida', 'falhou', 'sem_ia')),
    -- O que foi pedido à IA; NULL na cópia.
    parametros        jsonb,
    -- 128 bits aleatórios; vai no QR da folha (A7). Nunca sai na resposta por ora.
    qr_token          text        NOT NULL UNIQUE CHECK (qr_token ~ '^[0-9a-f]{32}$'),
    copiada_de        bigint      REFERENCES provas (id) ON DELETE RESTRICT,
    rascunho_job_id   bigint      UNIQUE REFERENCES jobs (id) ON DELETE RESTRICT,
    -- Regra 8: modelo e versão do prompt do rascunho sugerido pela IA.
    ia_modelo         text        CHECK (char_length(ia_modelo) BETWEEN 1 AND 200),
    ia_versao_prompt  text        CHECK (char_length(ia_versao_prompt) BETWEEN 1 AND 100),
    criado_em         timestamptz NOT NULL DEFAULT now(),
    atualizado_em     timestamptz NOT NULL DEFAULT now(),
    confirmada_em     timestamptz,
    CONSTRAINT provas_confirmada_check CHECK ((status = 'confirmada') = (confirmada_em IS NOT NULL)),
    -- Rascunho de IA tem job; cópia não tem.
    CONSTRAINT provas_job_check CHECK ((geracao = 'sem_ia') = (rascunho_job_id IS NULL)),
    -- Só confirma depois de a geração terminar.
    CONSTRAINT provas_confirmada_geracao_check CHECK (status = 'rascunho' OR geracao <> 'pendente'),
    CONSTRAINT provas_id_turma_key UNIQUE (id, turma_id)
);
CREATE INDEX provas_turma_disciplina_idx ON provas (turma_id, disciplina_id);

-- Materiais usados no pedido do rascunho. A FK composta garante que são da turma da
-- prova; a disciplina é conferida pela API.
CREATE TABLE prova_materiais (
    prova_id    bigint NOT NULL,
    material_id bigint NOT NULL,
    turma_id    bigint NOT NULL,
    PRIMARY KEY (prova_id, material_id),
    CONSTRAINT prova_materiais_prova_fkey FOREIGN KEY (prova_id, turma_id)
        REFERENCES provas (id, turma_id) ON DELETE CASCADE,
    CONSTRAINT prova_materiais_material_fkey FOREIGN KEY (material_id, turma_id)
        REFERENCES materiais (id, turma_id) ON DELETE RESTRICT
);
CREATE INDEX prova_materiais_material_idx ON prova_materiais (material_id);

CREATE TABLE prova_questoes (
    id           bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    prova_id     bigint        NOT NULL REFERENCES provas (id) ON DELETE CASCADE,
    ordem        int           NOT NULL CHECK (ordem >= 1),
    tipo         text          NOT NULL CHECK (tipo IN ('objetiva', 'discursiva')),
    enunciado    text          NOT NULL CHECK (char_length(enunciado) BETWEEN 1 AND 5000),
    alternativas text[]        NOT NULL DEFAULT '{}',
    -- Índice (a partir de 0) da alternativa certa; só na objetiva.
    gabarito     int,
    -- Critério de correção; só na discursiva.
    criterio     text          CHECK (char_length(criterio) BETWEEN 1 AND 5000),
    pontos       numeric(6, 2) NOT NULL CHECK (pontos > 0),
    CONSTRAINT prova_questoes_ordem_key UNIQUE (prova_id, ordem),
    CONSTRAINT prova_questoes_forma_check CHECK (
        (tipo = 'objetiva' AND cardinality(alternativas) >= 2 AND criterio IS NULL
            AND gabarito IS NOT NULL AND gabarito >= 0 AND gabarito < cardinality(alternativas))
        OR (tipo = 'discursiva' AND cardinality(alternativas) = 0 AND gabarito IS NULL AND criterio IS NOT NULL)
    )
);

-- Regra 5 no banco (defesa em profundidade; a API recusa antes): prova confirmada
-- não muda nem some, e as questões dela também não.
CREATE FUNCTION provas_imutavel() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
    IF OLD.status = 'confirmada' THEN
        RAISE EXCEPTION 'prova % confirmada é imutável', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    -- Em qualquer status, a identidade da prova não muda: a política lê turma e
    -- disciplina antes da transação do pedido.
    IF TG_OP = 'UPDATE' AND (NEW.turma_id, NEW.disciplina_id, NEW.criado_por, NEW.qr_token, NEW.tipo)
            IS DISTINCT FROM (OLD.turma_id, OLD.disciplina_id, OLD.criado_por, OLD.qr_token, OLD.tipo)
        OR TG_OP = 'UPDATE' AND (NEW.copiada_de, NEW.rascunho_job_id, NEW.parametros)
            IS DISTINCT FROM (OLD.copiada_de, OLD.rascunho_job_id, OLD.parametros) THEN
        RAISE EXCEPTION 'identidade da prova % não muda', OLD.id USING ERRCODE = 'check_violation';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER provas_imutavel BEFORE UPDATE OR DELETE ON provas
    FOR EACH ROW EXECUTE FUNCTION provas_imutavel();

CREATE FUNCTION prova_questoes_imutavel() RETURNS trigger LANGUAGE plpgsql AS $$
DECLARE
    alvo bigint;
BEGIN
    IF TG_OP = 'INSERT' THEN
        alvo := NEW.prova_id;
    ELSE
        alvo := OLD.prova_id;
    END IF;
    IF TG_OP = 'UPDATE' AND NEW.prova_id <> OLD.prova_id THEN
        RAISE EXCEPTION 'questão não muda de prova' USING ERRCODE = 'check_violation';
    END IF;
    -- FOR SHARE conflita com o UPDATE que confirma: confirmar e mexer nas questões
    -- ficam em série mesmo fora da API.
    PERFORM 1 FROM provas WHERE id = alvo FOR SHARE;
    IF EXISTS (SELECT 1 FROM provas WHERE id = alvo AND status = 'confirmada') THEN
        RAISE EXCEPTION 'questões da prova % confirmada são imutáveis', alvo USING ERRCODE = 'check_violation';
    END IF;
    IF TG_OP = 'DELETE' THEN
        RETURN OLD;
    END IF;
    RETURN NEW;
END $$;

CREATE TRIGGER prova_questoes_imutavel BEFORE INSERT OR UPDATE OR DELETE ON prova_questoes
    FOR EACH ROW EXECUTE FUNCTION prova_questoes_imutavel();
