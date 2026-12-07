"""Cliente de LLM falso para testes: sem rede, respostas roteirizadas."""

from __future__ import annotations

import json
from collections.abc import Callable
from typing import Any

from pydantic import BaseModel

from worker.ia.cliente import RespostaIA, interpretar

Roteiro = str | dict[str, Any] | BaseException


class ClienteFalso:
    """Devolve as respostas na ordem (texto, dict ou exceção) e registra cada chamada.

    A resposta passa pela mesma validação do cliente real (`interpretar`).
    Com `responder`, a resposta é calculada a partir da chamada.
    """

    def __init__(
        self,
        respostas: list[Roteiro] | None = None,
        *,
        responder: Callable[[dict[str, Any]], Roteiro] | None = None,
        modelo: str = "falso/modelo",
    ):
        self._respostas = list(respostas or [])
        self._responder = responder
        self.modelo = modelo
        self.chamadas: list[dict[str, Any]] = []

    def gerar[T: BaseModel](
        self, *, instrucoes: str, dados: str, esquema: type[T], versao_prompt: str
    ) -> RespostaIA[T]:
        chamada = {
            "instrucoes": instrucoes,
            "dados": dados,
            "esquema": esquema,
            "versao_prompt": versao_prompt,
        }
        self.chamadas.append(chamada)
        if self._responder is not None:
            item = self._responder(chamada)
        elif self._respostas:
            item = self._respostas.pop(0)
        else:
            raise AssertionError("ClienteFalso sem resposta roteirizada")
        if isinstance(item, BaseException):
            raise item
        texto = item if isinstance(item, str) else json.dumps(item)
        return RespostaIA(
            dados=interpretar(texto, esquema), modelo=self.modelo, versao_prompt=versao_prompt
        )
