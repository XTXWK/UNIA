"""Leitura de materiais no armazenamento compatível com S3 (atrás de interface).

O worker só lê, com credencial própria (só leitura em `materiais/*` do bucket), e só chaves no
formato que a API gera (`materiais/<hex>`).
"""

from __future__ import annotations

import re
from collections.abc import Mapping
from contextlib import closing
from dataclasses import dataclass, field
from typing import Protocol

from worker.config import ErroConfiguracao
from worker.registro import ErroPermanente, ErroRetentavel

RE_CHAVE = re.compile(r"^materiais/[0-9a-f]{1,128}$")


class ErroArmazenamento(ErroRetentavel):
    """Falha ao ler do armazenamento (rede, 5xx): pode dar certo depois."""


class Armazenamento(Protocol):
    def ler(self, chave: str, max_bytes: int) -> bytes:
        """Bytes do objeto. Objeto ausente ou grande demais: ErroPermanente."""
        ...


def validar_chave(chave: str) -> None:
    if not RE_CHAVE.fullmatch(chave):
        raise ErroPermanente("chave de material fora do formato materiais/<hex>")


@dataclass(frozen=True)
class ConfigS3:
    endpoint: str
    bucket: str
    access_key: str = field(repr=False)
    secret_key: str = field(repr=False)
    usar_ssl: bool = False
    regiao: str = "us-east-1"


def carregar_s3(env: Mapping[str, str]) -> ConfigS3:
    valores = {}
    for nome in ("S3_ENDPOINT", "S3_BUCKET", "S3_ACCESS_KEY", "S3_SECRET_KEY"):
        valores[nome] = env.get(nome, "").strip()
        if not valores[nome]:
            raise ErroConfiguracao(f"{nome} é obrigatória para ler os materiais")
    endpoint = valores["S3_ENDPOINT"]
    if "://" in endpoint or "/" in endpoint:
        raise ErroConfiguracao("S3_ENDPOINT é host:porta, sem esquema (use S3_USE_SSL)")
    ssl = env.get("S3_USE_SSL", "false").strip().lower()
    if ssl not in {"true", "false"}:
        raise ErroConfiguracao("S3_USE_SSL precisa ser true ou false")
    return ConfigS3(
        endpoint=endpoint,
        bucket=valores["S3_BUCKET"],
        access_key=valores["S3_ACCESS_KEY"],
        secret_key=valores["S3_SECRET_KEY"],
        usar_ssl=ssl == "true",
        regiao=env.get("S3_REGION", "").strip() or "us-east-1",
    )


class ArmazenamentoS3:
    def __init__(self, cfg: ConfigS3):
        import boto3
        from botocore.config import Config as BotoConfig

        self._bucket = cfg.bucket
        esquema = "https" if cfg.usar_ssl else "http"
        self._s3 = boto3.client(
            "s3",
            endpoint_url=f"{esquema}://{cfg.endpoint}",
            aws_access_key_id=cfg.access_key,
            aws_secret_access_key=cfg.secret_key,
            region_name=cfg.regiao,
            config=BotoConfig(
                signature_version="s3v4",
                s3={"addressing_style": "path"},
                connect_timeout=10,
                read_timeout=60,
                retries={"max_attempts": 2, "mode": "standard"},
            ),
        )

    def __repr__(self) -> str:
        return f"ArmazenamentoS3(bucket={self._bucket!r})"

    def ler(self, chave: str, max_bytes: int) -> bytes:
        from botocore.exceptions import BotoCoreError, ClientError

        validar_chave(chave)
        try:
            obj = self._s3.get_object(Bucket=self._bucket, Key=chave)
            with closing(obj["Body"]) as corpo:
                if int(obj.get("ContentLength") or 0) > max_bytes:
                    raise ErroPermanente("material grande demais para o rascunho")
                dados = corpo.read(max_bytes + 1)
        except ClientError as e:
            codigo = str(e.response.get("Error", {}).get("Code", ""))
            if codigo in {"NoSuchKey", "404", "NotFound"}:
                raise ErroPermanente("material não encontrado no armazenamento") from None
            if codigo in {"AccessDenied", "403"}:
                raise ErroArmazenamento(
                    "acesso negado ao material (credencial do worker)"
                ) from None
            raise ErroArmazenamento(f"falha ao ler material ({codigo[:40]})") from None
        except BotoCoreError as e:
            raise ErroArmazenamento(f"falha ao ler material ({type(e).__name__})") from None
        if len(dados) > max_bytes:
            raise ErroPermanente("material grande demais para o rascunho")
        return dados


class ArmazenamentoFalso:
    """Para testes: dicionário chave → bytes, ou um erro em toda leitura."""

    def __init__(self, arquivos: dict[str, bytes], erro: Exception | None = None):
        self.arquivos = arquivos
        self.erro = erro
        self.lidas: list[str] = []

    def ler(self, chave: str, max_bytes: int) -> bytes:
        validar_chave(chave)
        self.lidas.append(chave)
        if self.erro is not None:
            raise self.erro
        if chave not in self.arquivos:
            raise ErroPermanente("material não encontrado no armazenamento")
        dados = self.arquivos[chave]
        if len(dados) > max_bytes:
            raise ErroPermanente("material grande demais para o rascunho")
        return dados
