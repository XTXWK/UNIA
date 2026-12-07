"""Configuração do worker, só por variáveis de ambiente, validada na inicialização."""

from __future__ import annotations

import math
from collections.abc import Mapping
from dataclasses import dataclass, field
from datetime import timedelta
from typing import Any

from worker import registro
from worker.registro import TIPOS_TESTE, tipos_conhecidos


class ErroConfiguracao(Exception):
    """Configuração ausente ou inválida: o worker não sobe."""


@dataclass(frozen=True)
class Config:
    database_url: str = field(repr=False)
    tipos: frozenset[str]
    # Prazo da posse de um job. Precisa passar da duração máxima de um job (as chamadas de IA
    # têm timeout próprio, menor que isto); vencido, outro worker retoma o job.
    posse: timedelta = timedelta(seconds=600)
    intervalo: timedelta = timedelta(seconds=2)
    espera_base: timedelta = timedelta(seconds=30)
    espera_max: timedelta = timedelta(seconds=3600)
    arquivo_batimento: str = ""
    saude_max: timedelta | None = None
    log_level: str = "INFO"
    # Só quando há tipo de IA em WORKER_TIPOS (o repr de ConfigIA não mostra a chave).
    ia: Any = None  # worker.ia.config.ConfigIA
    # Só quando há tipo que lê materiais (o repr de ConfigS3 não mostra as chaves).
    s3: Any = None  # worker.armazenamento.ConfigS3


def _segundos(env: Mapping[str, str], nome: str, padrao: float, minimo: float) -> timedelta:
    bruto = env.get(nome, "").strip()
    if not bruto:
        return timedelta(seconds=padrao)
    try:
        valor = float(bruto)
    except ValueError:
        raise ErroConfiguracao(f"{nome} precisa ser um número de segundos") from None
    if not math.isfinite(valor) or valor < minimo or valor > 86400:
        raise ErroConfiguracao(f"{nome} precisa estar entre {minimo} e 86400 segundos")
    return timedelta(seconds=valor)


def carregar(env: Mapping[str, str]) -> Config:
    database_url = env.get("DATABASE_URL", "").strip()
    if not database_url:
        raise ErroConfiguracao("DATABASE_URL é obrigatória")

    tipos = frozenset(t.strip() for t in env.get("WORKER_TIPOS", "").split(",") if t.strip())
    desconhecidos = tipos - tipos_conhecidos()
    if desconhecidos:
        raise ErroConfiguracao(f"WORKER_TIPOS com tipo desconhecido: {sorted(desconhecidos)}")
    if tipos & TIPOS_TESTE and (
        env.get("WORKER_TIPOS_TESTE", "") != "1" or env.get("APP_ENV", "") != "desenvolvimento"
    ):
        raise ErroConfiguracao(
            "tipos de teste só com WORKER_TIPOS_TESTE=1 e APP_ENV=desenvolvimento"
        )

    log_level = env.get("LOG_LEVEL", "info").strip().upper() or "INFO"
    if log_level not in {"DEBUG", "INFO", "WARNING", "ERROR"}:
        raise ErroConfiguracao("LOG_LEVEL precisa ser debug, info, warning ou error")

    posse = _segundos(env, "WORKER_POSSE_SEGUNDOS", 600, 1)
    ia = None
    if tipos & registro.TIPOS_IA:
        from worker.ia.config import carregar_ia

        ia = carregar_ia(env, posse)
    s3 = None
    if tipos & registro.TIPOS_ARMAZENAMENTO:
        from worker.armazenamento import carregar_s3

        s3 = carregar_s3(env)

    espera_base = _segundos(env, "WORKER_ESPERA_BASE_SEGUNDOS", 30, 0)
    espera_max = _segundos(env, "WORKER_ESPERA_MAX_SEGUNDOS", 3600, 0)
    return Config(
        database_url=database_url,
        tipos=tipos,
        posse=posse,
        intervalo=_segundos(env, "WORKER_INTERVALO_SEGUNDOS", 2, 0.05),
        espera_base=espera_base,
        espera_max=max(espera_max, espera_base),
        arquivo_batimento=env.get("WORKER_ARQUIVO_BATIMENTO", "").strip(),
        saude_max=(
            _segundos(env, "WORKER_SAUDE_MAX_SEGUNDOS", 0, 1)
            if env.get("WORKER_SAUDE_MAX_SEGUNDOS", "").strip()
            else None
        ),
        log_level=log_level,
        ia=ia,
        s3=s3,
    )
