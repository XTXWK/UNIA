"""Tipo de job só para teste (B2): ecoa a mensagem, com sono e falha controlados."""

from __future__ import annotations

import time
from typing import Any

from pydantic import BaseModel, ConfigDict, Field

from worker.registro import Contexto, ErroRetentavel, validar


class EntradaEco(BaseModel):
    model_config = ConfigDict(extra="forbid", strict=True)

    mensagem: str = Field(max_length=1000)
    dormir: float = Field(default=0, ge=0, le=120)
    dormir_nas_tentativas: list[int] = Field(default_factory=list, max_length=20)
    falhar_nas_tentativas: list[int] = Field(default_factory=list, max_length=20)


def processar_eco(payload: dict[str, Any], ctx: Contexto) -> dict[str, Any]:
    entrada = validar(EntradaEco, payload)
    if ctx.tentativa in entrada.falhar_nas_tentativas:
        raise ErroRetentavel(f"falha pedida na tentativa {ctx.tentativa}")
    if entrada.dormir and ctx.tentativa in entrada.dormir_nas_tentativas:
        time.sleep(entrada.dormir)
    return {"eco": entrada.mensagem, "tentativa": ctx.tentativa}
