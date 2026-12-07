"""Acrescenta os hashes sha256 do PyPI a cada linha `pacote==versão` de um requirements.

Uso (dentro de worker/): python scripts/fixar_hashes.py requirements.txt requirements-dev.txt

Só biblioteca padrão. Lê os hashes de todos os arquivos publicados daquela versão
(https://pypi.org/pypi/<pacote>/<versão>/json), para valer em qualquer plataforma (Linux no
Docker e no CI, Windows no dev). Depois disso, instale com `pip install --require-hashes`.
"""

from __future__ import annotations

import json
import re
import sys
import urllib.request
from pathlib import Path

RE_LINHA = re.compile(r"^(?P<nome>[A-Za-z0-9._-]+)==(?P<versao>[A-Za-z0-9._+-]+)(?P<resto>.*)$")


def hashes(nome: str, versao: str) -> list[str]:
    url = f"https://pypi.org/pypi/{nome}/{versao}/json"
    with urllib.request.urlopen(url, timeout=30) as resp:
        dados = json.load(resp)
    return sorted({u["digests"]["sha256"] for u in dados["urls"]})


def linhas_logicas(texto: str) -> list[str]:
    """Junta as continuações (barra no fim) e tira os --hash de uma rodada anterior."""
    saida: list[str] = []
    atual = ""
    for linha in texto.splitlines():
        continua = linha.rstrip().endswith("\\")
        pedaco = linha.rstrip()[:-1] if continua else linha
        atual = f"{atual} {pedaco.strip()}" if atual else pedaco
        if not continua:
            saida.append(re.sub(r"\s*--hash=\S+", "", atual).rstrip())
            atual = ""
    if atual:
        saida.append(re.sub(r"\s*--hash=\S+", "", atual).rstrip())
    return saida


def fixar(caminho: Path) -> None:
    saida: list[str] = []
    for linha in linhas_logicas(caminho.read_text(encoding="utf-8")):
        m = RE_LINHA.match(linha.strip())
        if not m:
            saida.append(linha)
            continue
        resto = m["resto"]
        if "#" in resto:
            # O pip não aceita comentário depois da barra de continuação: vai na linha de cima.
            resto, comentario = resto.split("#", 1)
            saida.append("# " + comentario.strip())
        saida.append(f"{m['nome']}=={m['versao']}{resto.rstrip()} \\")
        hs = hashes(m["nome"], m["versao"])
        for j, h in enumerate(hs):
            fim = " \\" if j < len(hs) - 1 else ""
            saida.append(f"    --hash=sha256:{h}{fim}")
    caminho.write_text("\n".join(saida) + "\n", encoding="utf-8", newline="\n")


if __name__ == "__main__":
    for arg in sys.argv[1:]:
        fixar(Path(arg))
        print(f"hashes fixados em {arg}")
