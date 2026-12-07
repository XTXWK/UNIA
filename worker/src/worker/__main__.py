"""Ponto de entrada: python -m worker."""

from __future__ import annotations

import logging
import os
import signal
import sys
import threading

import psycopg

from worker.config import ErroConfiguracao, carregar
from worker.laco import Worker
from worker.registro import TIPOS_TESTE, Recursos, env_dos_jobs, montar_handlers

log = logging.getLogger("worker")


def main() -> int:
    try:
        cfg = carregar(os.environ)
        cliente_ia = None
        if cfg.ia is not None:
            from worker.ia.openrouter import ClienteOpenRouter

            cliente_ia = ClienteOpenRouter(cfg.ia)
        armazenamento = None
        if cfg.s3 is not None:
            from worker.armazenamento import ArmazenamentoS3

            armazenamento = ArmazenamentoS3(cfg.s3)
        handlers = montar_handlers(
            cfg.tipos,
            Recursos(
                cliente_ia=cliente_ia,
                armazenamento=armazenamento,
                env=env_dos_jobs(os.environ),
            ),
        )
    except ErroConfiguracao as e:
        print(f"worker: configuração inválida: {e}", file=sys.stderr)
        return 2

    logging.basicConfig(
        level=cfg.log_level,
        format="%(asctime)s %(levelname)s %(name)s %(message)s",
        stream=sys.stdout,
    )
    if cfg.ia is not None:
        from worker.ia.openrouter import silenciar_sdk

        silenciar_sdk()
    if not cfg.tipos:
        log.warning("WORKER_TIPOS vazio: nenhum job será processado")
    if cfg.tipos & TIPOS_TESTE:
        log.warning(
            "tipos de teste ativos: %s (só desenvolvimento)", ",".join(cfg.tipos & TIPOS_TESTE)
        )
    log.info("worker iniciado; tipos=%s", ",".join(sorted(cfg.tipos)) or "-")

    parar = threading.Event()

    def ao_sinal(_signum: int, _frame: object) -> None:
        # Só sinaliza: logar dentro do handler de sinal pode travar no lock do logging.
        parar.set()

    signal.signal(signal.SIGTERM, ao_sinal)
    signal.signal(signal.SIGINT, ao_sinal)

    while not parar.is_set():
        try:
            with psycopg.connect(cfg.database_url, connect_timeout=10) as conn:
                Worker(conn, handlers, cfg).rodar(parar)
        except psycopg.Error as e:
            # Banco fora ou tabela ainda não migrada: tenta de novo sem derrubar o processo.
            # Só o tipo do erro vai ao log (a mensagem pode citar a URL do banco).
            log.error("erro de banco (%s); nova tentativa em 5 s", type(e).__name__)
            parar.wait(5)
        except Exception as e:
            # Último nível: sem traceback (a mensagem pode trazer dados de um job).
            log.critical("erro inesperado (%s); encerrando", type(e).__name__)
            return 1
    log.info("sinal recebido; worker encerrado")
    return 0


if __name__ == "__main__":
    sys.exit(main())
