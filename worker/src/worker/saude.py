"""Healthcheck do container: o laço bateu no arquivo há pouco tempo?

Uso: python -m worker.saude. Sai com 0 se WORKER_ARQUIVO_BATIMENTO foi tocado há no máximo
WORKER_SAUDE_MAX_SEGUNDOS (padrão: posse + 30 s, porque um job longo segura o laço).
"""

from __future__ import annotations

import os
import sys
import time
from datetime import timedelta

from worker.config import ErroConfiguracao, carregar


def main() -> int:
    try:
        cfg = carregar(os.environ)
    except ErroConfiguracao:
        return 1
    if not cfg.arquivo_batimento:
        return 1
    try:
        idade = time.time() - os.path.getmtime(cfg.arquivo_batimento)
    except OSError:
        return 1
    limite = (cfg.saude_max or cfg.posse + timedelta(seconds=30)).total_seconds()
    return 0 if idade <= limite else 1


if __name__ == "__main__":
    sys.exit(main())
