"""Interface do cliente de LLM, resposta e erros."""

from __future__ import annotations

import json
from dataclasses import dataclass
from typing import Any, Protocol

from pydantic import BaseModel, ValidationError

from worker.registro import ErroRetentavel, loc_segura, nomes_de_campo


@dataclass(frozen=True)
class RespostaIA[T: BaseModel]:
    """Resposta já validada contra o esquema, com o que a regra 8 manda guardar."""

    dados: T
    modelo: str
    versao_prompt: str


class ErroIA(ErroRetentavel):
    """Falha ao falar com o provedor (rede, limite, 5xx). Pode dar certo depois."""


class ErroRespostaInvalida(ErroIA):
    """O modelo respondeu fora do esquema. Nada dele é gravado; o job tenta de novo."""


class ClienteLLM(Protocol):
    def gerar[T: BaseModel](
        self, *, instrucoes: str, dados: str, esquema: type[T], versao_prompt: str
    ) -> RespostaIA[T]:
        """Pede ao modelo uma resposta no formato de `esquema`.

        `instrucoes` vai como mensagem de sistema e nunca leva dado de fora; `dados` (texto de
        aluno, material) vai em mensagem separada, já delimitado por quem chama.
        """
        ...


def interpretar[T: BaseModel](conteudo: Any, esquema: type[T]) -> T:
    """Valida o texto devolvido pelo modelo. A mensagem de erro não cita valores."""
    if not isinstance(conteudo, str) or not conteudo.strip():
        raise ErroRespostaInvalida("resposta do modelo vazia")
    try:
        bruto = json.loads(conteudo, parse_constant=_recusar_constante)
    except ValueError:
        raise ErroRespostaInvalida("resposta do modelo não é JSON") from None
    try:
        return esquema.model_validate(bruto)
    except ValidationError as e:
        conhecidos = nomes_de_campo(esquema)
        campos = sorted({loc_segura(err, conhecidos) for err in e.errors()})
        raise ErroRespostaInvalida(
            f"resposta do modelo fora do esquema: {', '.join(campos)[:300]}"
        ) from None


def _recusar_constante(_nome: str) -> object:
    raise ValueError("NaN e Infinity não são JSON")


def esquema_estrito(esquema: type[BaseModel]) -> dict[str, Any]:
    """JSON Schema para a saída estruturada no modo estrito.

    Todo objeto fecha `additionalProperties` e exige todos os campos. Restrições de valor
    (tamanho, mínimo, máximo) saem do esquema enviado, porque nem todo provedor as aceita;
    elas continuam valendo na validação local com pydantic, que é a que decide.
    """
    retirar = {
        "default",
        "title",
        "format",
        "pattern",
        "minLength",
        "maxLength",
        "minimum",
        "maximum",
        "exclusiveMinimum",
        "exclusiveMaximum",
        "minItems",
        "maxItems",
        "multipleOf",
    }

    def limpar(no: Any) -> Any:
        if isinstance(no, list):
            return [limpar(v) for v in no]
        if not isinstance(no, dict):
            return no
        saida = {}
        for k, v in no.items():
            if k == "properties" and isinstance(v, dict):
                saida[k] = {nome: limpar(sub) for nome, sub in v.items()}
            elif k not in retirar:
                saida[k] = limpar(v)
        if saida.get("type") == "object" and isinstance(saida.get("properties"), dict):
            saida["additionalProperties"] = False
            saida["required"] = list(saida["properties"])
        return saida

    return limpar(esquema.model_json_schema())
