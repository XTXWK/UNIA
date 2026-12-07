"""ClienteLLM para o OpenRouter, pelo SDK da OpenAI com a URL base trocada."""

from __future__ import annotations

import logging
import re

import httpx2
import openai
from openai import OpenAI
from pydantic import BaseModel

from worker.ia.cliente import (
    ErroIA,
    ErroRespostaInvalida,
    RespostaIA,
    esquema_estrito,
    interpretar,
)
from worker.ia.config import ConfigIA
from worker.registro import ErroPermanente

log = logging.getLogger("worker")

# Modelo devolvido pelo provedor: só o que cabe no campo `modelo` da API (até 200, sem controle).
RE_MODELO_RESPOSTA = re.compile(r"^[\x21-\x7e]{1,200}$")
# Pedido que o provedor recusa: repetir não adianta (formato, chave recusada, moderação).
STATUS_PERMANENTE = {400, 401, 403, 404, 413, 422}
# Loggers que, em DEBUG, registrariam o pedido inteiro (instruções e texto de aluno).
LOGGERS_RUIDOSOS = ("openai", "httpx2", "httpcore2", "httpx", "httpcore")


def silenciar_sdk() -> None:
    """Nunca abaixo de WARNING, qualquer que seja LOG_LEVEL ou OPENAI_LOG."""
    for nome in LOGGERS_RUIDOSOS:
        logging.getLogger(nome).setLevel(logging.WARNING)


class ClienteOpenRouter:
    def __init__(self, cfg: ConfigIA, http_client: httpx2.Client | None = None):
        self._cfg = cfg
        if http_client is None:
            # Sem seguir redirecionamento (o corpo, com texto de aluno, iria a outro host) e sem
            # ler HTTPS_PROXY/SSL_CERT_FILE do ambiente.
            http_client = httpx2.Client(
                follow_redirects=False,
                trust_env=False,
                timeout=httpx2.Timeout(cfg.timeout, connect=10),
            )
        self._sdk = OpenAI(
            # Sempre explícitos: o SDK cairia em OPENAI_API_KEY e OPENAI_BASE_URL.
            api_key=cfg.api_key,
            base_url=cfg.base_url,
            timeout=cfg.timeout,
            max_retries=cfg.max_retries,
            http_client=http_client,
        )
        # OPENAI_ORG_ID / OPENAI_PROJECT_ID do ambiente viram cabeçalhos para um terceiro.
        self._sdk.organization = None
        self._sdk.project = None
        silenciar_sdk()

    def __repr__(self) -> str:
        return f"ClienteOpenRouter(modelo={self._cfg.modelo!r})"

    def gerar[T: BaseModel](
        self, *, instrucoes: str, dados: str, esquema: type[T], versao_prompt: str
    ) -> RespostaIA[T]:
        try:
            resp = self._sdk.chat.completions.create(
                model=self._cfg.modelo,
                messages=[
                    {"role": "system", "content": instrucoes},
                    {"role": "user", "content": dados},
                ],
                temperature=self._cfg.temperatura,
                max_tokens=self._cfg.max_tokens,
                response_format={
                    "type": "json_schema",
                    "json_schema": {
                        "name": esquema.__name__,
                        "strict": True,
                        "schema": esquema_estrito(esquema),
                    },
                },
                # OpenRouter: só provedores que aceitam todos os parâmetros do pedido. Sem isso,
                # um provedor sem saída estruturada ignoraria o esquema em silêncio.
                extra_body={"provider": {"require_parameters": True}},
            )
        except openai.APIStatusError as e:
            # O corpo do erro pode ecoar o pedido: só o status vai à mensagem.
            log.warning("ia: provedor respondeu %d (%s)", e.status_code, versao_prompt)
            if e.status_code in STATUS_PERMANENTE or 300 <= e.status_code < 400:
                raise ErroPermanente(f"provedor de IA recusou o pedido ({e.status_code})") from None
            raise ErroIA(f"provedor de IA indisponível ({e.status_code})") from None
        except openai.APIError as e:
            log.warning("ia: falha ao chamar o provedor (%s)", type(e).__name__)
            raise ErroIA(f"falha ao chamar o provedor de IA ({type(e).__name__})") from None

        modelo = getattr(resp, "model", None)
        if not isinstance(modelo, str) or not RE_MODELO_RESPOSTA.match(modelo):
            modelo = self._cfg.modelo
        uso = getattr(resp, "usage", None)
        log.info(
            "ia: modelo=%s versao_prompt=%s tokens=%s",
            modelo,
            versao_prompt,
            getattr(uso, "total_tokens", "?"),
        )

        escolhas = getattr(resp, "choices", None)
        if not isinstance(escolhas, list) or not escolhas:
            raise ErroRespostaInvalida("resposta do provedor em formato inesperado")
        escolha = escolhas[0]
        if getattr(escolha, "finish_reason", None) == "length":
            raise ErroRespostaInvalida("resposta do modelo cortada (limite de tokens)")
        mensagem = getattr(escolha, "message", None)
        dados_validos = interpretar(getattr(mensagem, "content", None), esquema)
        return RespostaIA(dados=dados_validos, modelo=modelo, versao_prompt=versao_prompt)
