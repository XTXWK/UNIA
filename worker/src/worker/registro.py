"""Tipos de job conhecidos, contexto e erros que um job pode levantar."""

from __future__ import annotations

from collections.abc import Callable, Mapping
from dataclasses import dataclass, field
from typing import Any

from pydantic import BaseModel, ValidationError


@dataclass(frozen=True)
class Contexto:
    """O que o job sabe sobre a própria execução (nunca quem pediu)."""

    job_id: int
    tentativa: int


Handler = Callable[[dict[str, Any], Contexto], dict[str, Any]]


class ErroJob(Exception):
    """Erro com mensagem segura para gravar em jobs.erro (sem dado do payload)."""


class ErroPermanente(ErroJob):
    """Tentar de novo não adianta (payload inválido, tipo desconhecido): vira failed."""


class ErroRetentavel(ErroJob):
    """Pode dar certo na próxima tentativa (provedor fora, resposta inválida do modelo)."""


# Tipos que só existem para teste; exigem WORKER_TIPOS_TESTE=1.
TIPOS_TESTE = frozenset({"teste_eco"})
# Tipos que chamam o modelo: com algum deles em WORKER_TIPOS, a chave do OpenRouter é exigida.
TIPOS_IA: frozenset[str] = frozenset({"draft_exam", "suggest_grade"})
# Tipos que leem arquivos do armazenamento S3: exigem S3_* na inicialização.
TIPOS_ARMAZENAMENTO: frozenset[str] = frozenset({"draft_exam"})


@dataclass(frozen=True)
class Recursos:
    """Dependências entregues às fábricas de handler (montadas uma vez, no main)."""

    cliente_ia: Any = None  # worker.ia.cliente.ClienteLLM
    armazenamento: Any = None  # worker.armazenamento.Armazenamento
    # Só as variáveis que os jobs usam (lista em VARIAVEIS_JOBS), nunca o ambiente inteiro.
    env: Mapping[str, str] = field(default_factory=dict, repr=False)


# Variáveis do ambiente que chegam às fábricas de handler. Segredos (chave de IA, senha do
# banco) não entram: chegam já dentro dos clientes montados no main.
VARIAVEIS_JOBS: frozenset[str] = frozenset(
    {
        # draft_exam (B4): tetos com os mesmos nomes e padrões da API.
        "PROVA_MAX_QUESTOES",
        "PROVA_MAX_ALTERNATIVAS",
        "PROVA_MAX_PONTOS",
        "MATERIAL_MAX_BYTES",
        "DRAFT_MAX_CARACTERES",
    }
)


def env_dos_jobs(env: Mapping[str, str]) -> dict[str, str]:
    return {k: v for k, v in env.items() if k in VARIAVEIS_JOBS}


def tipos_conhecidos() -> frozenset[str]:
    return frozenset(_fabricas()) | TIPOS_TESTE


def _fabricas() -> dict[str, Callable[[Recursos], Handler]]:
    # Import tardio: os módulos dos jobs importam este.
    from worker.jobs import draft_exam, suggest_grade

    return {"draft_exam": draft_exam.fabrica, "suggest_grade": suggest_grade.fabrica}


def montar_handlers(tipos: frozenset[str], recursos: Recursos) -> dict[str, Handler]:
    from worker.jobs.teste import processar_eco

    fabricas = _fabricas()
    handlers: dict[str, Handler] = {}
    for tipo in tipos:
        if tipo == "teste_eco":
            handlers[tipo] = processar_eco
        else:
            handlers[tipo] = fabricas[tipo](recursos)
    return handlers


def validar[M: BaseModel](modelo: type[M], dados: Any, rotulo: str = "payload") -> M:
    """Valida com pydantic; a mensagem cita só os campos, nunca os valores (texto de aluno)."""
    try:
        return modelo.model_validate(dados)
    except ValidationError as e:
        conhecidos = nomes_de_campo(modelo)
        campos = sorted({loc_segura(err, conhecidos) for err in e.errors()})
        raise ErroPermanente(f"{rotulo} inválido: {', '.join(campos)[:300]}") from None


def nomes_de_campo(modelo: type[BaseModel]) -> frozenset[str]:
    """Todos os nomes de campo declarados no modelo e nos modelos aninhados."""
    nomes: set[str] = set()

    def andar(no: Any) -> None:
        if isinstance(no, dict):
            props = no.get("properties")
            if isinstance(props, dict):
                nomes.update(props)
            for v in no.values():
                andar(v)
        elif isinstance(no, list):
            for v in no:
                andar(v)

    andar(modelo.model_json_schema())
    return frozenset(nomes)


def loc_segura(err: Any, conhecidos: frozenset[str]) -> str:
    """Caminho do erro só com campos declarados e índices; o resto vira "?".

    Uma chave desconhecida (extra_forbidden) ou de um dict pode ser dado (até nome de aluno).
    """
    partes = []
    for p in err["loc"]:
        if isinstance(p, int) or p in conhecidos:
            partes.append(str(p))
        else:
            partes.append("?")
    caminho = ".".join(partes) or "(raiz)"
    if err.get("type") == "extra_forbidden":
        return f"{caminho} (campo não permitido)"
    return caminho
