"""Extração e limpeza de texto: materiais (PDF e OOXML) e texto devolvido pelo modelo.

Os arquivos vêm do professor e são tratados como hostis: assinatura conferida, tetos de
tamanho (inclusive descompactado), XML sem DTD. Arquivo que não dá para ler devolve texto
vazio (o job decide o que fazer); nada aqui levanta erro com conteúdo do arquivo.
"""

from __future__ import annotations

import io
import logging
import multiprocessing
import re
import unicodedata
import warnings
import zipfile
from xml.etree import ElementTree as ET

MIME_PDF = "application/pdf"
MIME_DOCX = "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
MIME_PPTX = "application/vnd.openxmlformats-officedocument.presentationml.presentation"
MIME_XLSX = "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"
MIME_PNG = "image/png"
MIME_JPEG = "image/jpeg"
MIMES_ACEITOS = frozenset({MIME_PDF, MIME_DOCX, MIME_PPTX, MIME_XLSX, MIME_PNG, MIME_JPEG})

MAX_PAGINAS_PDF = 300
MAX_ENTRADAS_ZIP = 5000
MAX_XML_BYTES = 20 * 1024 * 1024
MAX_ZIP_TOTAL = 60 * 1024 * 1024
NULO = bytes([0])
BOMS_UTF16 = (bytes([0xFF, 0xFE]), bytes([0xFE, 0xFF]))

NS_W = "{http://schemas.openxmlformats.org/wordprocessingml/2006/main}"
NS_A = "{http://schemas.openxmlformats.org/drawingml/2006/main}"
NS_S = "{http://schemas.openxmlformats.org/spreadsheetml/2006/main}"

SEPARADOR_LINHA = chr(0x2028)
SEPARADOR_PARAGRAFO = chr(0x2029)
RE_SLIDE = re.compile(r"^ppt/slides/slide(\d+)\.xml$")

# Extração de PDF num processo descartável: um PDF feito para travar o pypdf (laço, CPU,
# memória) não segura o worker. Estourou o prazo, o processo é morto e o material fica sem texto.
PDF_PRAZO_SEGUNDOS = 60
# Limites do processo filho (só onde há `resource`, ou seja, Linux no Docker e no CI).
FILHO_MEMORIA_BYTES = 1024 * 1024 * 1024
FILHO_CPU_SEGUNDOS = 60


def _silenciar_pypdf() -> None:
    # O pypdf avisa sobre PDFs malformados (log e warnings): nada disso, com trechos do
    # arquivo, deve ir ao log nem ao stderr.
    # Nível acima de CRITICAL no pai: os filhos (pypdf._reader...) herdam e nada passa.
    logging.getLogger("pypdf").setLevel(logging.CRITICAL + 1)
    warnings.filterwarnings("ignore", module="pypdf")


_silenciar_pypdf()


def limpar(texto: str, *, multilinha: bool = True) -> str:
    """Tira caracteres de controle e de formato (bidi, largura zero) e espaços das pontas.

    Mesma regra que a API confere (`texto` em api/internal/provas/validacao.go): fica só o que
    ela aceita. Quebras de linha viram "\\n".
    """
    texto = texto.replace("\r\n", "\n").replace("\r", "\n")
    saida = []
    for ch in texto:
        if multilinha and ch in "\n\t":
            saida.append(ch)
            continue
        if ch in (SEPARADOR_LINHA, SEPARADOR_PARAGRAFO):
            continue
        # Cs: surrogate solto, que o jsonb do Postgres recusa.
        if unicodedata.category(ch) in ("Cc", "Cf", "Cs"):
            continue
        saida.append(ch)
    return "".join(saida).strip()


def extrair(mime: str, dados: bytes, max_caracteres: int) -> str:
    """Texto do material, já limpo e cortado. Vazio se o tipo não tem texto ou não deu para ler."""
    try:
        if mime == MIME_PDF and dados.startswith(b"%PDF-"):
            bruto = executar_isolado(_pdf, (dados, max_caracteres), PDF_PRAZO_SEGUNDOS) or ""
        elif mime in (MIME_DOCX, MIME_PPTX, MIME_XLSX) and dados.startswith(b"PK\x03\x04"):
            bruto = _ooxml(mime, dados)
        else:
            # Imagens (PNG/JPEG) ficam fora na B4; conteúdo que não bate com o tipo também.
            return ""
    except Exception:
        # Arquivo hostil: qualquer falha de leitura vira "sem texto", sem a mensagem.
        return ""
    texto = re.sub(r"[ \t]+", " ", limpar(bruto))
    texto = re.sub(r"\n{3,}", "\n\n", texto)
    return texto[:max_caracteres].strip()


def executar_isolado(alvo, args: tuple, prazo: float):
    """Roda `alvo(*args)` num processo novo (spawn), com prazo. Devolve None se falhar ou estourar.

    `alvo` precisa ser uma função de nível de módulo (vai ao filho por nome).
    """
    ctx = multiprocessing.get_context("spawn")
    leitura, escrita = ctx.Pipe(duplex=False)
    filho = ctx.Process(target=_filho, args=(escrita, alvo, args), daemon=True)
    filho.start()
    escrita.close()
    try:
        if not leitura.poll(prazo):
            return None
        ok, valor = leitura.recv()
        return valor if ok else None
    except (EOFError, OSError):
        return None
    finally:
        if filho.is_alive():
            filho.kill()
        filho.join(timeout=5)
        leitura.close()


def _filho(escrita, alvo, args: tuple) -> None:
    try:
        import resource  # só existe em Unix

        resource.setrlimit(resource.RLIMIT_AS, (FILHO_MEMORIA_BYTES, FILHO_MEMORIA_BYTES))
        resource.setrlimit(resource.RLIMIT_CPU, (FILHO_CPU_SEGUNDOS, FILHO_CPU_SEGUNDOS))
    except (ImportError, ValueError, OSError):
        pass
    _silenciar_pypdf()
    try:
        escrita.send((True, alvo(*args)))
    except BaseException:
        # Sem a mensagem: pode trazer trecho do arquivo.
        escrita.send((False, None))
    finally:
        escrita.close()


def _pdf(dados: bytes, max_caracteres: int) -> str:
    from pypdf import PdfReader

    leitor = PdfReader(io.BytesIO(dados))
    if leitor.is_encrypted:
        return ""
    partes: list[str] = []
    total = 0
    for i, pagina in enumerate(leitor.pages):
        if i >= MAX_PAGINAS_PDF or total >= max_caracteres:
            break
        texto = pagina.extract_text() or ""
        partes.append(texto)
        total += len(texto)
    return "\n\n".join(partes)


def _ooxml(mime: str, dados: bytes) -> str:
    with zipfile.ZipFile(io.BytesIO(dados)) as z:
        entradas = z.infolist()
        if len(entradas) > MAX_ENTRADAS_ZIP:
            return ""
        if sum(e.file_size for e in entradas) > MAX_ZIP_TOTAL:
            return ""
        if mime == MIME_DOCX:
            raiz = _xml(z, "word/document.xml")
            return "\n".join(_paragrafos(raiz, f"{NS_W}p", f"{NS_W}t")) if raiz is not None else ""
        if mime == MIME_PPTX:
            slides = sorted(
                (int(m.group(1)), e.filename) for e in entradas if (m := RE_SLIDE.match(e.filename))
            )
            textos = []
            for _, nome in slides:
                raiz = _xml(z, nome)
                if raiz is not None:
                    textos.append("\n".join(_paragrafos(raiz, f"{NS_A}p", f"{NS_A}t")))
            return "\n\n".join(textos)
        raiz = _xml(z, "xl/sharedStrings.xml")
        if raiz is None:
            return ""
        return "\n".join(
            "".join(t.text or "" for t in si.iter(f"{NS_S}t")) for si in raiz.iter(f"{NS_S}si")
        )


def _xml(z: zipfile.ZipFile, nome: str) -> ET.Element | None:
    try:
        info = z.getinfo(nome)
    except KeyError:
        return None
    if info.file_size > MAX_XML_BYTES:
        return None
    with z.open(info) as f:
        # O tamanho do cabeçalho pode mentir: lê no máximo o teto + 1.
        bruto = f.read(MAX_XML_BYTES + 1)
    if len(bruto) > MAX_XML_BYTES:
        return None
    # Só UTF-8 (a busca abaixo olha bytes ASCII): UTF-16/32 com BOM ou bytes nulos é recusado.
    if NULO in bruto or bruto.startswith(BOMS_UTF16):
        return None
    # OOXML não usa DTD; recusar evita entidades (expansão exponencial, entidade externa).
    if b"<!DOCTYPE" in bruto or b"<!ENTITY" in bruto:
        return None
    return ET.fromstring(bruto)  # noqa: S314 - sem DTD (conferido acima)


def _paragrafos(raiz: ET.Element, tag_p: str, tag_t: str) -> list[str]:
    paragrafos = []
    for p in raiz.iter(tag_p):
        texto = "".join(t.text or "" for t in p.iter(tag_t))
        if texto.strip():
            paragrafos.append(texto)
    if not paragrafos:
        # Sem parágrafos marcados (arquivo simplificado): junta os textos soltos.
        soltos = " ".join(t.text or "" for t in raiz.iter(tag_t)).strip()
        return [soltos] if soltos else []
    return paragrafos
