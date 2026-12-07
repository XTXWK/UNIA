"""Fixtures dos testes do worker.

Os testes de integração criam um banco descartável por teste e aplicam a migration da
tabela de jobs lida do próprio repositório (api/internal/migrate/migrations/0001_jobs.sql),
para o esquema dos testes ser sempre o da API. Precisam de TEST_DATABASE_URL; sem ela, são
pulados (no CI sempre rodam).
"""

from __future__ import annotations

import os
import secrets
from collections.abc import Iterator
from pathlib import Path

import psycopg
import pytest
from psycopg.conninfo import conninfo_to_dict, make_conninfo

RAIZ_REPO = Path(__file__).resolve().parents[2]
MIGRATION_JOBS = RAIZ_REPO / "api" / "internal" / "migrate" / "migrations" / "0001_jobs.sql"


@pytest.fixture
def db_url() -> Iterator[str]:
    admin_url = os.environ.get("TEST_DATABASE_URL", "")
    if not admin_url:
        pytest.skip("TEST_DATABASE_URL não definido; teste de integração pulado (no CI roda)")
    nome = "wtest_" + secrets.token_hex(6)
    with psycopg.connect(admin_url, autocommit=True) as admin:
        admin.execute(f"CREATE DATABASE {nome}")  # nome gerado aqui, nunca de fora
    params = conninfo_to_dict(admin_url)
    params["dbname"] = nome
    url = make_conninfo(**params)
    try:
        with psycopg.connect(url, autocommit=True) as conn:
            conn.execute(MIGRATION_JOBS.read_text(encoding="utf-8"))
        yield url
    finally:
        with psycopg.connect(admin_url, autocommit=True) as admin:
            admin.execute(f"DROP DATABASE IF EXISTS {nome} WITH (FORCE)")


@pytest.fixture
def conn(db_url: str) -> Iterator[psycopg.Connection]:
    with psycopg.connect(db_url) as c:
        yield c
