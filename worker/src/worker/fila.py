"""Operações na tabela jobs (contrato em docs/spec/jobs.md).

Posse: o worker pega um job com FOR UPDATE SKIP LOCKED, marca `running`, soma uma tentativa e
define `locked_until`. O valor exato de `locked_until` gravado na posse serve de token: concluir
ou falhar só grava se o job ainda estiver `running` com esse mesmo valor. Assim um worker cuja
posse venceu e foi retomada por outro não grava nada, e o resultado nunca é duplicado nem
sobrescrito (idempotência por id do job).

Cada função roda na própria transação e faz commit antes de voltar.
"""

from __future__ import annotations

from collections.abc import Sequence
from dataclasses import dataclass
from datetime import datetime, timedelta
from typing import Any

import psycopg
from psycopg.types.json import Jsonb

ERRO_MAX = 1000


@dataclass(frozen=True)
class Posse:
    id: int
    tipo: str
    payload: Any
    tentativas: int
    max_tentativas: int
    token: datetime


def pegar(conn: psycopg.Connection, tipos: Sequence[str], posse: timedelta) -> Posse | None:
    if not tipos:
        return None
    with conn.transaction():
        row = conn.execute(
            """
            UPDATE jobs
               SET status = 'running',
                   tentativas = tentativas + 1,
                   locked_until = clock_timestamp() + %(posse)s,
                   updated_at = now()
             WHERE id = (
                   SELECT id FROM jobs
                    WHERE status = 'pending'
                      AND run_after <= now()
                      AND tentativas < max_tentativas
                      AND tipo = ANY(%(tipos)s)
                    ORDER BY run_after, id
                    LIMIT 1
                      FOR UPDATE SKIP LOCKED)
            RETURNING id, tipo, payload, tentativas, max_tentativas, locked_until
            """,
            {"posse": posse, "tipos": list(tipos)},
        ).fetchone()
    if row is None:
        return None
    return Posse(*row)


def concluir(conn: psycopg.Connection, posse: Posse, result: dict[str, Any]) -> bool:
    """Grava o resultado. Devolve False se a posse já não é deste worker (nada gravado)."""
    with conn.transaction():
        cur = conn.execute(
            """
            UPDATE jobs
               SET status = 'done', result = %s, erro = NULL, locked_until = NULL,
                   updated_at = now()
             WHERE id = %s AND status = 'running' AND locked_until = %s
            """,
            (Jsonb(result), posse.id, posse.token),
        )
        return cur.rowcount == 1


def falhar(
    conn: psycopg.Connection,
    posse: Posse,
    erro: str,
    *,
    permanente: bool,
    espera: timedelta,
) -> bool:
    """Registra o erro. Volta para a fila (com espera) ou vira failed se permanente/esgotado."""
    with conn.transaction():
        cur = conn.execute(
            """
            UPDATE jobs
               SET status = CASE WHEN %(perm)s OR tentativas >= max_tentativas
                                 THEN 'failed' ELSE 'pending' END,
                   run_after = CASE WHEN %(perm)s OR tentativas >= max_tentativas
                                    THEN run_after ELSE now() + %(espera)s END,
                   erro = %(erro)s,
                   locked_until = NULL,
                   updated_at = now()
             WHERE id = %(id)s AND status = 'running' AND locked_until = %(token)s
            """,
            {
                "perm": permanente,
                "espera": espera,
                "erro": erro.replace(chr(0), "")[:ERRO_MAX],
                "id": posse.id,
                "token": posse.token,
            },
        )
        return cur.rowcount == 1


def recuperar_vencidos(conn: psycopg.Connection) -> int:
    """Devolve à fila os jobs com posse vencida (a tentativa já foi contada na posse).

    Esgotadas as tentativas, o job vira failed. Também encerra pendentes que, por algum
    motivo, já não têm tentativa sobrando (senão ficariam presos para sempre).
    """
    with conn.transaction():
        cur = conn.execute(
            """
            UPDATE jobs
               SET status = CASE WHEN tentativas >= max_tentativas
                                 THEN 'failed' ELSE 'pending' END,
                   erro = CASE
                            WHEN status = 'pending'
                            THEN left(COALESCE(erro || '; ', '') || 'tentativas esgotadas', 1000)
                            WHEN tentativas >= max_tentativas
                            THEN 'posse vencida (worker caiu ou demorou); tentativas esgotadas'
                            ELSE 'posse vencida (worker caiu ou demorou); devolvido à fila'
                          END,
                   locked_until = NULL,
                   updated_at = now()
             WHERE id IN (
                   SELECT id FROM jobs
                    WHERE (status = 'running' AND locked_until < now())
                       OR (status = 'pending' AND tentativas >= max_tentativas)
                      FOR UPDATE SKIP LOCKED)
            """
        )
        return cur.rowcount
