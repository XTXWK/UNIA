"""B2: derrubar o worker no meio de um job não perde nem duplica trabalho.

Sobe o worker de verdade (python -m worker) num subprocesso, espera ele pegar um job lento,
mata o processo sem aviso (SIGKILL no Linux, TerminateProcess no Windows) e confere que outro
worker retoma o job depois que a posse vence, com um resultado só.
"""

from __future__ import annotations

import os
import subprocess
import sys
import time
from datetime import timedelta
from pathlib import Path

import psycopg
from psycopg.types.json import Jsonb

from worker.config import Config
from worker.jobs.teste import processar_eco
from worker.laco import Worker

SRC = Path(__file__).resolve().parents[1] / "src"


def esperar(cond, timeout: float = 30.0) -> None:
    fim = time.monotonic() + timeout
    while time.monotonic() < fim:
        if cond():
            return
        time.sleep(0.1)
    raise AssertionError("condição não atingida a tempo")


def estado(conn: psycopg.Connection, job_id: int) -> tuple:
    row = conn.execute(
        "SELECT status, result, tentativas FROM jobs WHERE id = %s", (job_id,)
    ).fetchone()
    conn.commit()
    return row


def test_matar_worker_no_meio_nao_perde_nem_duplica(db_url, conn):
    job_id = conn.execute(
        "INSERT INTO jobs (tipo, payload) VALUES ('teste_eco', %s) RETURNING id",
        (Jsonb({"mensagem": "oi", "dormir": 60, "dormir_nas_tentativas": [1]}),),
    ).fetchone()[0]
    conn.commit()

    env = {
        **os.environ,
        "PYTHONPATH": str(SRC),
        "DATABASE_URL": db_url,
        "WORKER_TIPOS": "teste_eco",
        "WORKER_TIPOS_TESTE": "1",
        "APP_ENV": "desenvolvimento",
        "WORKER_POSSE_SEGUNDOS": "2",
        "WORKER_INTERVALO_SEGUNDOS": "0.2",
    }
    proc = subprocess.Popen(
        [sys.executable, "-m", "worker"],
        env=env,
        stdout=subprocess.PIPE,
        stderr=subprocess.STDOUT,
    )
    try:
        esperar(lambda: estado(conn, job_id)[0] == "running")
        proc.kill()
        proc.wait(timeout=10)
    finally:
        if proc.poll() is None:
            proc.kill()
        saida = proc.stdout.read().decode(errors="replace") if proc.stdout else ""
    status, result, tentativas = estado(conn, job_id)
    assert (status, result, tentativas) == ("running", None, 1), saida

    cfg = Config(
        database_url=db_url,
        tipos=frozenset({"teste_eco"}),
        posse=timedelta(seconds=30),
        espera_base=timedelta(seconds=0),
        espera_max=timedelta(seconds=0),
    )
    w = Worker(conn, {"teste_eco": processar_eco}, cfg)
    # Enquanto a posse do worker morto não vence, ninguém pega o job.
    assert w.executar_um() is False
    time.sleep(2.2)
    assert w.executar_um() is True
    assert w.executar_um() is False

    status, result, tentativas = estado(conn, job_id)
    assert status == "done"
    assert result == {"eco": "oi", "tentativa": 2}
    assert tentativas == 2
