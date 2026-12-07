-- Fila de jobs (contrato em docs/spec/jobs.md, dono: Dev B).
-- tipo é texto livre de propósito: a B2 usa um tipo de teste; API e worker validam.
CREATE TABLE jobs (
    id             bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    tipo           text        NOT NULL,
    status         text        NOT NULL DEFAULT 'pending'
                   CHECK (status IN ('pending', 'running', 'done', 'failed')),
    payload        jsonb       NOT NULL DEFAULT '{}',
    result         jsonb,
    erro           text,
    tentativas     int         NOT NULL DEFAULT 0 CHECK (tentativas >= 0),
    max_tentativas int         NOT NULL DEFAULT 3 CHECK (max_tentativas > 0),
    locked_until   timestamptz,
    run_after      timestamptz NOT NULL DEFAULT now(),
    created_at     timestamptz NOT NULL DEFAULT now(),
    updated_at     timestamptz NOT NULL DEFAULT now()
);

-- Pegar o próximo job pendente (FOR UPDATE SKIP LOCKED ordenado por run_after).
CREATE INDEX jobs_pegar_idx ON jobs (run_after) WHERE status = 'pending';
-- Achar jobs com posse vencida para devolver à fila.
CREATE INDEX jobs_posse_vencida_idx ON jobs (locked_until) WHERE status = 'running';
