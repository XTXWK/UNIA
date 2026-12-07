"""Configuração lida do ambiente e validada na inicialização."""

from __future__ import annotations

import subprocess
import sys
from datetime import timedelta
from pathlib import Path

import pytest

from worker.config import ErroConfiguracao, carregar

SRC = Path(__file__).resolve().parents[1] / "src"
BASE = {"DATABASE_URL": "postgres://u:senha-super-secreta@h/db"}


def test_padroes():
    cfg = carregar(BASE)
    assert cfg.tipos == frozenset()
    assert cfg.posse == timedelta(seconds=600)
    assert cfg.espera_base == timedelta(seconds=30)


def test_database_url_obrigatoria():
    with pytest.raises(ErroConfiguracao, match="DATABASE_URL"):
        carregar({})
    with pytest.raises(ErroConfiguracao, match="DATABASE_URL"):
        carregar({"DATABASE_URL": "  "})


def test_senha_nao_aparece_no_repr():
    assert "senha-super-secreta" not in repr(carregar(BASE))


def test_tipo_desconhecido_recusado():
    with pytest.raises(ErroConfiguracao, match="desconhecido"):
        carregar({**BASE, "WORKER_TIPOS": "nao_existe"})


@pytest.mark.parametrize(
    "extra",
    [
        {},
        {"WORKER_TIPOS_TESTE": "1"},
        {"APP_ENV": "desenvolvimento"},
        {"WORKER_TIPOS_TESTE": "1", "APP_ENV": "producao"},
    ],
)
def test_tipo_de_teste_so_com_as_duas_marcas(extra):
    with pytest.raises(ErroConfiguracao, match="WORKER_TIPOS_TESTE"):
        carregar({**BASE, "WORKER_TIPOS": "teste_eco", **extra})


def test_tipo_de_teste_com_as_duas_marcas():
    cfg = carregar(
        {
            **BASE,
            "WORKER_TIPOS": " teste_eco , ",
            "WORKER_TIPOS_TESTE": "1",
            "APP_ENV": "desenvolvimento",
        }
    )
    assert cfg.tipos == frozenset({"teste_eco"})


@pytest.mark.parametrize(
    ("var", "valor"),
    [
        ("WORKER_POSSE_SEGUNDOS", "0"),
        ("WORKER_POSSE_SEGUNDOS", "abc"),
        ("WORKER_POSSE_SEGUNDOS", "nan"),
        ("WORKER_INTERVALO_SEGUNDOS", "-1"),
        ("WORKER_ESPERA_BASE_SEGUNDOS", "inf"),
        ("WORKER_ESPERA_MAX_SEGUNDOS", "-5"),
        ("WORKER_SAUDE_MAX_SEGUNDOS", "x"),
    ],
)
def test_numeros_invalidos(var, valor):
    with pytest.raises(ErroConfiguracao, match=var):
        carregar({**BASE, var: valor})


def test_main_falha_clara_sem_config():
    proc = subprocess.run(
        [sys.executable, "-m", "worker"],
        env={"PYTHONPATH": str(SRC), "SYSTEMROOT": __import__("os").environ.get("SYSTEMROOT", "")},
        capture_output=True,
        text=True,
        timeout=30,
        check=False,
    )
    assert proc.returncode == 2
    assert "DATABASE_URL" in proc.stderr
