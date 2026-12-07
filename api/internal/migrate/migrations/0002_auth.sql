-- A2: convite, cadastro, confirmação de e-mail, sessão e limite de tentativas.
-- Tokens nunca ficam em claro: guardamos só o SHA-256 (token_hash).
-- Papéis e vínculos entram na A3a.

CREATE TABLE usuarios (
    id                  bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    usuario             text        NOT NULL UNIQUE CHECK (usuario = lower(usuario)),
    email               text        NOT NULL UNIQUE CHECK (email = lower(email)),
    senha_hash          text        NOT NULL,
    email_confirmado_em timestamptz,
    criado_em           timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE convites (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash bytea       NOT NULL UNIQUE,
    email      text        NOT NULL CHECK (email = lower(email)),
    expira_em  timestamptz NOT NULL,
    usado_em   timestamptz,
    usuario_id bigint      REFERENCES usuarios (id) ON DELETE SET NULL,
    criado_em  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE confirmacoes_email (
    id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash bytea       NOT NULL UNIQUE,
    usuario_id bigint      NOT NULL REFERENCES usuarios (id) ON DELETE CASCADE,
    expira_em  timestamptz NOT NULL,
    usado_em   timestamptz,
    criado_em  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE sessoes (
    id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    token_hash    bytea       NOT NULL UNIQUE,
    usuario_id    bigint      NOT NULL REFERENCES usuarios (id) ON DELETE CASCADE,
    criada_em     timestamptz NOT NULL,
    ultimo_uso_em timestamptz NOT NULL,
    expira_em     timestamptz NOT NULL,
    revogada_em   timestamptz
);
CREATE INDEX sessoes_usuario_idx ON sessoes (usuario_id);

-- Falhas de login. chave = 'u:<usuario normalizado>' ou 'ip:<endereço>'.
CREATE TABLE tentativas_login (
    id    bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    chave text        NOT NULL,
    em    timestamptz NOT NULL
);
CREATE INDEX tentativas_login_chave_idx ON tentativas_login (chave, em);
