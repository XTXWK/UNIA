"""Critérios de pronto da B3: cliente de LLM atrás de interface, sem rede nos testes."""

from __future__ import annotations

import json
import logging
from datetime import timedelta

import httpx2
import pytest
from pydantic import BaseModel, ConfigDict, Field

from worker.config import ErroConfiguracao
from worker.ia.cliente import ClienteLLM, ErroIA, ErroRespostaInvalida, RespostaIA
from worker.ia.config import ConfigIA, carregar_ia
from worker.ia.falso import ClienteFalso
from worker.ia.openrouter import ClienteOpenRouter
from worker.registro import ErroPermanente, ErroRetentavel

CHAVE = "sk-or-v1-chave-de-teste-nunca-real"
ENV = {"OPENROUTER_API_KEY": CHAVE, "OPENROUTER_MODEL": "provedor/modelo-a"}


class Saida(BaseModel):
    model_config = ConfigDict(extra="forbid")

    nota: float = Field(ge=0, le=10)
    texto: str = Field(max_length=200)


# --- configuração: chave validada na inicialização, modelo e parâmetros vindos do ambiente -----


@pytest.mark.parametrize("valor", [None, "", "   ", "com espaço no meio", "curta"])
def test_chave_ausente_ou_invalida_falha_clara(valor):
    env = dict(ENV)
    if valor is None:
        del env["OPENROUTER_API_KEY"]
    else:
        env["OPENROUTER_API_KEY"] = valor
    with pytest.raises(ErroConfiguracao, match="OPENROUTER_API_KEY"):
        carregar_ia(env)


def test_chave_da_openai_nao_substitui_a_do_openrouter():
    env = {"OPENROUTER_MODEL": "provedor/modelo-a", "OPENAI_API_KEY": "sk-openai-qualquer-coisa"}
    with pytest.raises(ErroConfiguracao, match="OPENROUTER_API_KEY"):
        carregar_ia(env)


def test_chave_nao_aparece_no_repr_nem_no_erro():
    cfg = carregar_ia(ENV)
    assert CHAVE not in repr(cfg)
    with pytest.raises(ErroConfiguracao) as exc:
        carregar_ia({**ENV, "OPENROUTER_MODEL": ""})
    assert CHAVE not in str(exc.value)


def test_modelo_e_parametros_vem_do_ambiente():
    cfg = carregar_ia(
        {
            **ENV,
            "OPENROUTER_MODEL": "outro/modelo-b:free",
            "OPENROUTER_TEMPERATURA": "0.7",
            "OPENROUTER_MAX_TOKENS": "1234",
            "OPENROUTER_TIMEOUT_SEGUNDOS": "45",
        }
    )
    assert cfg.modelo == "outro/modelo-b:free"
    assert cfg.temperatura == 0.7
    assert cfg.max_tokens == 1234
    assert cfg.timeout == 45
    assert cfg.base_url == "https://openrouter.ai/api/v1"


@pytest.mark.parametrize(
    ("var", "valor"),
    [
        ("OPENROUTER_MODEL", ""),
        ("OPENROUTER_MODEL", "sem-barra"),
        ("OPENROUTER_MODEL", "a/" + "b" * 300),
        ("OPENROUTER_BASE_URL", "http://openrouter.ai/api/v1"),
        ("OPENROUTER_BASE_URL", "ftp://x"),
        ("OPENROUTER_BASE_URL", "https://user:token@openrouter.ai/api/v1"),
        ("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1?k=segredo"),
        ("OPENROUTER_BASE_URL", "https://openrouter.ai/api/v1#x"),
        ("OPENROUTER_TEMPERATURA", "3"),
        ("OPENROUTER_TEMPERATURA", "nan"),
        ("OPENROUTER_MAX_TOKENS", "0"),
        ("OPENROUTER_MAX_TOKENS", "1.5"),
        ("OPENROUTER_TIMEOUT_SEGUNDOS", "0"),
    ],
)
def test_parametros_invalidos(var, valor):
    with pytest.raises(ErroConfiguracao, match=var):
        carregar_ia({**ENV, var: valor})


def test_posse_precisa_cobrir_o_tempo_maximo_da_chamada():
    with pytest.raises(ErroConfiguracao, match="WORKER_POSSE_SEGUNDOS"):
        carregar_ia({**ENV, "OPENROUTER_TIMEOUT_SEGUNDOS": "300"}, posse=timedelta(seconds=400))
    with pytest.raises(ErroConfiguracao, match="WORKER_POSSE_SEGUNDOS"):
        carregar_ia({**ENV, "OPENROUTER_TIMEOUT_SEGUNDOS": "120"}, posse=timedelta(seconds=270))
    carregar_ia({**ENV, "OPENROUTER_TIMEOUT_SEGUNDOS": "100"}, posse=timedelta(seconds=600))


# --- implementação OpenRouter (SDK da OpenAI) com transporte falso: nenhuma rede ---------------


def resposta_chat(conteudo: str | None, *, modelo="provedor/modelo-a-2026", fim="stop") -> dict:
    return {
        "id": "gen-1",
        "object": "chat.completion",
        "created": 0,
        "model": modelo,
        "choices": [
            {
                "index": 0,
                "finish_reason": fim,
                "message": {"role": "assistant", "content": conteudo},
            }
        ],
        "usage": {"prompt_tokens": 10, "completion_tokens": 5, "total_tokens": 15},
    }


class Transporte:
    def __init__(self, status=200, corpo=None):
        self.status = status
        self.corpo = corpo if corpo is not None else resposta_chat('{"nota": 7, "texto": "ok"}')
        self.pedidos: list[httpx2.Request] = []

    def __call__(self, request: httpx2.Request) -> httpx2.Response:
        self.pedidos.append(request)
        return httpx2.Response(self.status, json=self.corpo)


def cliente(transporte: Transporte, **env) -> ClienteOpenRouter:
    cfg = carregar_ia({**ENV, **env})
    return ClienteOpenRouter(
        cfg, http_client=httpx2.Client(transport=httpx2.MockTransport(transporte))
    )


def gerar(c: ClienteLLM) -> RespostaIA[Saida]:
    return c.gerar(
        instrucoes="Avalie.", dados="<<dados>>texto<</dados>>", esquema=Saida, versao_prompt="t/v1"
    )


def test_openrouter_monta_pedido_com_config_e_saida_estruturada():
    t = Transporte()
    r = gerar(cliente(t, OPENROUTER_TEMPERATURA="0.1", OPENROUTER_MAX_TOKENS="500"))
    assert r.dados == Saida(nota=7, texto="ok")
    (pedido,) = t.pedidos
    assert str(pedido.url) == "https://openrouter.ai/api/v1/chat/completions"
    assert pedido.headers["authorization"] == f"Bearer {CHAVE}"
    corpo = json.loads(pedido.content)
    assert corpo["model"] == "provedor/modelo-a"
    assert corpo["temperature"] == 0.1
    assert corpo["max_tokens"] == 500
    # Só provedores que aceitam todos os parâmetros (inclusive a saída estruturada).
    assert corpo["provider"]["require_parameters"] is True
    fmt = corpo["response_format"]
    assert fmt["type"] == "json_schema"
    assert fmt["json_schema"]["strict"] is True
    esquema = fmt["json_schema"]["schema"]
    assert esquema["additionalProperties"] is False
    assert sorted(esquema["required"]) == ["nota", "texto"]


def test_instrucoes_e_dados_em_mensagens_separadas():
    t = Transporte()
    gerar(cliente(t))
    mensagens = json.loads(t.pedidos[0].content)["messages"]
    assert mensagens == [
        {"role": "system", "content": "Avalie."},
        {"role": "user", "content": "<<dados>>texto<</dados>>"},
    ]


def test_trocar_modelo_e_so_configuracao():
    t = Transporte()
    gerar(cliente(t, OPENROUTER_MODEL="outro/modelo-b"))
    assert json.loads(t.pedidos[0].content)["model"] == "outro/modelo-b"


def test_registra_modelo_e_versao_do_prompt(caplog):
    caplog.set_level(logging.INFO, logger="worker")
    r = gerar(cliente(Transporte()))
    # O modelo registrado é o que o provedor diz ter usado.
    assert r.modelo == "provedor/modelo-a-2026"
    assert r.versao_prompt == "t/v1"
    log = caplog.text
    assert "provedor/modelo-a-2026" in log and "t/v1" in log
    assert "<<dados>>" not in log and "Avalie." not in log  # nada do pedido no log
    assert CHAVE not in log


def test_modelo_vazio_na_resposta_usa_o_configurado():
    r = gerar(cliente(Transporte(corpo=resposta_chat('{"nota": 1, "texto": "a"}', modelo=""))))
    assert r.modelo == "provedor/modelo-a"


@pytest.mark.parametrize(
    "corpo",
    [
        resposta_chat("isto não é json"),
        resposta_chat('{"nota": 7}'),
        resposta_chat('{"nota": 70, "texto": "fora do intervalo"}'),
        resposta_chat('{"nota": 7, "texto": "ok", "extra": 1}'),
        resposta_chat(None),
        resposta_chat('{"nota": 7, "texto": "ok"}', fim="length"),
        {**resposta_chat("{}"), "choices": []},
    ],
)
def test_resposta_invalida_vira_erro_tratavel(corpo):
    with pytest.raises(ErroRespostaInvalida) as exc:
        gerar(cliente(Transporte(corpo=corpo)))
    assert isinstance(exc.value, ErroRetentavel)
    assert "fora do intervalo" not in str(exc.value)


@pytest.mark.parametrize("status", [402, 408, 429, 500, 502])
def test_falha_do_provedor_e_retentavel(status, caplog):
    with pytest.raises(ErroIA) as exc:
        gerar(cliente(Transporte(status=status, corpo={"error": {"message": "segredo"}})))
    assert isinstance(exc.value, ErroRetentavel)
    assert "segredo" not in str(exc.value) and "segredo" not in caplog.text
    # Sem traceback encadeado que carregue o corpo do erro.
    assert exc.value.__cause__ is None and exc.value.__suppress_context__


@pytest.mark.parametrize("status", [400, 401, 403, 404, 422])
def test_pedido_recusado_pelo_provedor_e_permanente(status):
    with pytest.raises(ErroPermanente):
        gerar(cliente(Transporte(status=status, corpo={"error": {"message": "x"}})))


def test_sdk_nao_tenta_de_novo_sozinho():
    """Quem tenta de novo é a fila (com espera); o tempo de uma chamada fica previsível."""
    t = Transporte(status=500, corpo={"error": {}})
    with pytest.raises(ErroIA):
        gerar(cliente(t))
    assert len(t.pedidos) == 1


def test_redirecionamento_nao_e_seguido():
    pedidos = []

    def transporte(request):
        pedidos.append(request)
        return httpx2.Response(
            308, headers={"location": "http://outro.example/v1/chat/completions"}
        )

    cfg = carregar_ia(ENV)
    # Mesmo cliente HTTP que o de produção, só com o transporte trocado.
    http = httpx2.Client(follow_redirects=False, transport=httpx2.MockTransport(transporte))
    with pytest.raises(ErroPermanente):
        gerar(ClienteOpenRouter(cfg, http_client=http))
    assert len(pedidos) == 1 and pedidos[0].url.host == "openrouter.ai"


def test_cliente_de_producao_nao_segue_redirecionamento_nem_le_proxy_do_ambiente():
    c = ClienteOpenRouter(carregar_ia(ENV))
    http = c._sdk._client
    assert http.follow_redirects is False
    assert http.trust_env is False


def test_variaveis_openai_do_ambiente_sao_ignoradas(monkeypatch):
    monkeypatch.setenv("OPENAI_BASE_URL", "https://evil.example/v1")
    monkeypatch.setenv("OPENAI_API_KEY", "sk-openai-outra")
    monkeypatch.setenv("OPENAI_ORG_ID", "org-do-dev")
    monkeypatch.setenv("OPENAI_PROJECT_ID", "proj-do-dev")
    t = Transporte()
    gerar(cliente(t))
    (pedido,) = t.pedidos
    assert pedido.url.host == "openrouter.ai"
    assert pedido.headers["authorization"] == f"Bearer {CHAVE}"
    assert "openai-organization" not in pedido.headers
    assert "openai-project" not in pedido.headers


def test_log_em_debug_nao_mostra_pedido_resposta_nem_chave(caplog, monkeypatch):
    monkeypatch.setenv("OPENAI_LOG", "debug")
    caplog.set_level(logging.DEBUG)
    t = Transporte(corpo=resposta_chat('{"nota": 7, "texto": "MARCA-RESP-5d2"}'))
    c = cliente(t)
    c.gerar(
        instrucoes="MARCA-INSTR-7f3",
        dados="<<dados>>MARCA-ALUNO-91c<</dados>>",
        esquema=Saida,
        versao_prompt="t/v1",
    )
    for marca in ("MARCA-INSTR-7f3", "MARCA-ALUNO-91c", "MARCA-RESP-5d2", CHAVE):
        assert marca not in caplog.text


def test_nan_na_resposta_e_resposta_invalida():
    class SemLimite(BaseModel):
        nota: float

    t = Transporte(corpo=resposta_chat('{"nota": NaN}'))
    with pytest.raises(ErroRespostaInvalida):
        cliente(t).gerar(instrucoes="i", dados="d", esquema=SemLimite, versao_prompt="t/v1")


# --- cliente falso ----------------------------------------------------------------------------


def test_cliente_falso_registra_chamadas_e_valida_como_o_real():
    falso = ClienteFalso([{"nota": 3, "texto": "a"}, '{"nota": 99, "texto": "b"}'])
    r = gerar(falso)
    assert r.dados.nota == 3 and r.modelo == "falso/modelo" and r.versao_prompt == "t/v1"
    with pytest.raises(ErroRespostaInvalida):
        gerar(falso)
    assert [c["dados"] for c in falso.chamadas] == ["<<dados>>texto<</dados>>"] * 2
    assert falso.chamadas[0]["instrucoes"] == "Avalie."


def test_cliente_falso_pode_levantar_erro():
    falso = ClienteFalso([ErroIA("provedor fora")])
    with pytest.raises(ErroIA):
        gerar(falso)


def test_recursos_nao_mostram_o_ambiente():
    from worker.registro import Recursos, env_dos_jobs

    r = Recursos(env={"OPENROUTER_API_KEY": CHAVE})
    assert CHAVE not in repr(r)
    assert env_dos_jobs({"OPENROUTER_API_KEY": CHAVE, "DATABASE_URL": "x"}) == {}


def test_config_ia_sem_chave_no_repr():
    cfg = ConfigIA(api_key=CHAVE, modelo="a/b")
    assert CHAVE not in repr(cfg)


# --- inicialização do worker: tipo de IA sem chave não sobe ------------------------------------


@pytest.fixture
def tipo_ia_ficticio(monkeypatch):
    from worker import registro

    def fabrica(recursos):
        return lambda payload, ctx: {"modelo": recursos.cliente_ia.modelo}

    monkeypatch.setattr(registro, "TIPOS_IA", frozenset({"tipo_ia"}))
    monkeypatch.setattr(registro, "_fabricas", lambda: {"tipo_ia": fabrica})


def test_worker_com_tipo_de_ia_exige_chave_na_inicializacao(tipo_ia_ficticio):
    from worker.config import carregar

    base = {"DATABASE_URL": "postgres://x", "WORKER_TIPOS": "tipo_ia"}
    with pytest.raises(ErroConfiguracao, match="OPENROUTER_API_KEY"):
        carregar({**base, "OPENROUTER_MODEL": "a/b"})
    cfg = carregar({**base, **ENV})
    assert cfg.ia.modelo == "provedor/modelo-a"
    assert CHAVE not in repr(cfg)


def test_worker_sem_tipo_de_ia_nao_exige_chave(tipo_ia_ficticio):
    from worker.config import carregar

    assert carregar({"DATABASE_URL": "postgres://x"}).ia is None


def test_handler_recebe_o_cliente_pela_interface(tipo_ia_ficticio):
    from worker.registro import Recursos, montar_handlers

    handlers = montar_handlers(frozenset({"tipo_ia"}), Recursos(cliente_ia=ClienteFalso()))
    assert handlers["tipo_ia"]({}, None) == {"modelo": "falso/modelo"}
