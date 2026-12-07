"""Tipo de teste da B2 (sem jobs reais ainda)."""

from __future__ import annotations

import pytest

from worker.jobs.teste import processar_eco
from worker.registro import Contexto, ErroPermanente, ErroRetentavel


def test_eco_devolve_mensagem_e_tentativa():
    assert processar_eco({"mensagem": "oi"}, Contexto(job_id=1, tentativa=3)) == {
        "eco": "oi",
        "tentativa": 3,
    }


@pytest.mark.parametrize(
    "payload",
    [{}, {"mensagem": 1}, {"mensagem": "oi", "extra": True}, {"mensagem": "oi", "dormir": 999}],
)
def test_payload_invalido_e_erro_permanente_sem_valores(payload):
    with pytest.raises(ErroPermanente) as exc:
        processar_eco(payload, Contexto(job_id=1, tentativa=1))
    assert "999" not in str(exc.value)


def test_chave_desconhecida_nao_vai_para_o_erro():
    """Uma chave extra pode ser dado (até nome de aluno): só "?" vai ao erro."""
    with pytest.raises(ErroPermanente) as exc:
        processar_eco({"mensagem": "oi", "Maria da Silva 8B": 1}, Contexto(job_id=1, tentativa=1))
    assert "Maria" not in str(exc.value)
    assert "campo não permitido" in str(exc.value)


def test_falhar_nas_tentativas():
    payload = {"mensagem": "oi", "falhar_nas_tentativas": [1]}
    with pytest.raises(ErroRetentavel):
        processar_eco(payload, Contexto(job_id=1, tentativa=1))
    assert processar_eco(payload, Contexto(job_id=1, tentativa=2))["tentativa"] == 2
