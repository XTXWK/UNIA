"""Laço do worker: recupera posses vencidas, pega um job, processa e grava."""

from __future__ import annotations

import json
import logging
import threading
from datetime import timedelta
from pathlib import Path

import psycopg

from worker import fila
from worker.config import Config
from worker.registro import Contexto, ErroJob, ErroPermanente, Handler

log = logging.getLogger("worker")

NULO = chr(0)


def _tem_nulo(valor: object) -> bool:
    if isinstance(valor, str):
        return NULO in valor
    if isinstance(valor, dict):
        return any(_tem_nulo(k) or _tem_nulo(v) for k, v in valor.items())
    if isinstance(valor, list):
        return any(_tem_nulo(v) for v in valor)
    return False


class Worker:
    def __init__(self, conn: psycopg.Connection, handlers: dict[str, Handler], cfg: Config):
        self.conn = conn
        self.handlers = handlers
        self.cfg = cfg

    @staticmethod
    def espera(cfg: Config, tentativa: int) -> timedelta:
        """Espera exponencial entre tentativas, com teto."""
        fator = 2 ** min(max(tentativa - 1, 0), 30)
        return min(cfg.espera_base * fator, cfg.espera_max)

    def executar_um(self) -> bool:
        """Processa no máximo um job. Devolve True se pegou algum."""
        recuperados = fila.recuperar_vencidos(self.conn)
        if recuperados:
            log.warning("posses vencidas recuperadas: %d", recuperados)
        posse = fila.pegar(self.conn, sorted(self.handlers), self.cfg.posse)
        if posse is None:
            return False
        self.processar(posse)
        return True

    def processar(self, posse: fila.Posse) -> None:
        ctx = Contexto(job_id=posse.id, tentativa=posse.tentativas)
        log.info("job %d (%s) tentativa %d", posse.id, posse.tipo, posse.tentativas)
        try:
            handler = self.handlers.get(posse.tipo)
            if handler is None:
                raise ErroPermanente(f"tipo de job sem handler: {posse.tipo[:50]}")
            if not isinstance(posse.payload, dict):
                raise ErroPermanente("payload inválido: precisa ser um objeto JSON")
            result = handler(posse.payload, ctx)
            if not isinstance(result, dict):
                raise ErroPermanente("resultado do job não é um objeto")
            try:
                json.dumps(result, allow_nan=False)
            except (TypeError, ValueError):
                raise ErroPermanente("resultado do job não é JSON válido") from None
            # O jsonb do Postgres recusa o caractere nulo: melhor falhar agora, com motivo claro.
            if _tem_nulo(result):
                raise ErroPermanente("resultado do job contém caractere nulo")
        except ErroJob as e:
            permanente = isinstance(e, ErroPermanente)
            gravou = fila.falhar(
                self.conn,
                posse,
                str(e),
                permanente=permanente,
                espera=self.espera(self.cfg, posse.tentativas),
            )
            log.warning(
                "job %d falhou (%s, %s)%s",
                posse.id,
                type(e).__name__,
                "permanente" if permanente else "retentável",
                "" if gravou else "; posse perdida, nada gravado",
            )
            return
        except Exception as e:
            # A mensagem pode trazer dados do payload: grava e loga só o tipo da exceção.
            fila.falhar(
                self.conn,
                posse,
                f"erro interno ({type(e).__name__})",
                permanente=False,
                espera=self.espera(self.cfg, posse.tentativas),
            )
            log.error("job %d: erro interno %s", posse.id, type(e).__name__)
            return
        try:
            gravou = fila.concluir(self.conn, posse, result)
        except psycopg.DataError as e:
            # O banco recusou o conteúdo do resultado: não adianta tentar de novo.
            log.error("job %d: banco recusou o resultado (%s)", posse.id, type(e).__name__)
            fila.falhar(
                self.conn,
                posse,
                "banco recusou o resultado do job",
                permanente=True,
                espera=timedelta(0),
            )
            return
        if gravou:
            log.info("job %d concluído", posse.id)
        else:
            log.warning("job %d: posse perdida antes de concluir; resultado descartado", posse.id)

    def rodar(self, parar: threading.Event) -> None:
        """Processa até `parar` ser sinalizado. O job em andamento termina antes de sair."""
        while not parar.is_set():
            self.bater()
            pegou = self.executar_um()
            if not pegou:
                parar.wait(self.cfg.intervalo.total_seconds())

    def bater(self) -> None:
        if self.cfg.arquivo_batimento:
            Path(self.cfg.arquivo_batimento).touch()
