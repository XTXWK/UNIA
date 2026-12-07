"""Configuração do cliente de IA, validada na inicialização do worker."""

from __future__ import annotations

import math
import re
from collections.abc import Mapping
from dataclasses import dataclass, field
from datetime import timedelta
from urllib.parse import urlsplit

from worker.config import ErroConfiguracao

BASE_URL_PADRAO = "https://openrouter.ai/api/v1"
# Formato "provedor/modelo" do OpenRouter, com sufixo opcional (":free", ":nitro").
RE_MODELO = re.compile(r"^[a-z0-9][a-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._:-]*$")
RE_CHAVE = re.compile(r"^[\x21-\x7e]{16,512}$")


@dataclass(frozen=True)
class ConfigIA:
    api_key: str = field(repr=False)
    modelo: str
    base_url: str = BASE_URL_PADRAO
    temperatura: float = 0.2
    max_tokens: int = 4000
    timeout: float = 120
    # Sem novas tentativas dentro do SDK: quem tenta de novo é a fila, com espera e contando
    # tentativas. Assim o tempo máximo de uma chamada é previsível (ver a conta da posse).
    max_retries: int = 0


def _numero(env: Mapping[str, str], nome: str, padrao: float, minimo: float, maximo: float):
    bruto = env.get(nome, "").strip()
    if not bruto:
        return padrao
    try:
        valor = float(bruto)
    except ValueError:
        raise ErroConfiguracao(f"{nome} precisa ser um número") from None
    if not math.isfinite(valor) or not minimo <= valor <= maximo:
        raise ErroConfiguracao(f"{nome} precisa estar entre {minimo} e {maximo}")
    return valor


def carregar_ia(env: Mapping[str, str], posse: timedelta | None = None) -> ConfigIA:
    # A chave só vem de OPENROUTER_API_KEY. Ela é sempre passada explicitamente ao SDK, que
    # sem isso cairia em OPENAI_API_KEY. Nenhuma mensagem de erro cita o valor.
    chave = env.get("OPENROUTER_API_KEY", "").strip()
    if not chave:
        raise ErroConfiguracao("OPENROUTER_API_KEY é obrigatória para tipos de job com IA")
    if not RE_CHAVE.match(chave):
        raise ErroConfiguracao("OPENROUTER_API_KEY com formato inválido (16 a 512, sem espaço)")

    modelo = env.get("OPENROUTER_MODEL", "").strip()
    if not modelo or len(modelo) > 200 or not RE_MODELO.match(modelo):
        raise ErroConfiguracao(
            "OPENROUTER_MODEL é obrigatório no formato provedor/modelo (até 200 caracteres)"
        )

    base_url = env.get("OPENROUTER_BASE_URL", "").strip() or BASE_URL_PADRAO
    partes = urlsplit(base_url)
    if partes.scheme != "https" or not partes.hostname:
        raise ErroConfiguracao("OPENROUTER_BASE_URL precisa ser https (a chave vai junto)")
    if partes.username or partes.password or partes.query or partes.fragment:
        raise ErroConfiguracao("OPENROUTER_BASE_URL sem usuário, senha, query nem fragmento")

    max_tokens = _numero(env, "OPENROUTER_MAX_TOKENS", 4000, 1, 100_000)
    if max_tokens != int(max_tokens):
        raise ErroConfiguracao("OPENROUTER_MAX_TOKENS precisa ser inteiro")

    cfg = ConfigIA(
        api_key=chave,
        modelo=modelo,
        base_url=base_url.rstrip("/"),
        temperatura=_numero(env, "OPENROUTER_TEMPERATURA", 0.2, 0, 2),
        max_tokens=int(max_tokens),
        timeout=_numero(env, "OPENROUTER_TIMEOUT_SEGUNDOS", 120, 1, 900),
    )
    if posse is not None:
        # O timeout do cliente HTTP vale por operação (conectar, ler um pedaço), não para a
        # chamada inteira: o dobro dá folga para respostas que chegam aos poucos.
        pior_caso = timedelta(seconds=2 * cfg.timeout * (cfg.max_retries + 1) + 30)
        if posse <= pior_caso:
            raise ErroConfiguracao(
                "WORKER_POSSE_SEGUNDOS precisa passar de "
                f"{int(pior_caso.total_seconds())} s (timeout da IA vezes tentativas, mais folga)"
            )
    return cfg
