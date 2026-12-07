package materiais

import (
	"archive/zip"
	"bytes"
	"io"
	"path"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	maxTitulo      = 200
	maxNomeArquivo = 255
	// TamanhoAmostra is how many leading bytes DetectarTipo needs.
	TamanhoAmostra = 512
)

// tipoPermitido is one allowed file type: its MIME type and the leading bytes
// (signature) every such file starts with.
type tipoPermitido struct {
	mime       string
	assinatura []byte
}

var (
	assinaturaPDF  = []byte("%PDF-")
	assinaturaPNG  = []byte("\x89PNG\r\n\x1a\n")
	assinaturaJPEG = []byte("\xff\xd8\xff")
	// DOCX, PPTX and XLSX are ZIP containers.
	assinaturaZIP = []byte("PK\x03\x04")
)

// tiposPermitidos maps the lower-case extension to its type (premissa "Tipos e
// limite de arquivo de material" em docs/spec/perguntas-abertas.md).
var tiposPermitidos = map[string]tipoPermitido{
	".pdf":  {"application/pdf", assinaturaPDF},
	".png":  {"image/png", assinaturaPNG},
	".jpg":  {"image/jpeg", assinaturaJPEG},
	".jpeg": {"image/jpeg", assinaturaJPEG},
	".docx": {"application/vnd.openxmlformats-officedocument.wordprocessingml.document", assinaturaZIP},
	".pptx": {"application/vnd.openxmlformats-officedocument.presentationml.presentation", assinaturaZIP},
	".xlsx": {"application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", assinaturaZIP},
}

// DetectarTipo returns the MIME type of a file from its name AND its leading bytes:
// the extension must be allowed and the content must carry that type's signature.
// The type the client declares is never used. Anything else is ErrTipoNaoPermitido.
func DetectarTipo(nomeArquivo string, inicio []byte) (string, error) {
	i := strings.LastIndexByte(nomeArquivo, '.')
	if i < 0 {
		return "", ErrTipoNaoPermitido
	}
	t, ok := tiposPermitidos[strings.ToLower(nomeArquivo[i:])]
	if !ok || !bytes.HasPrefix(inicio, t.assinatura) {
		return "", ErrTipoNaoPermitido
	}
	return t.mime, nil
}

// ValidarTitulo trims s and requires 1 to 200 characters without control or
// invisible format characters.
func ValidarTitulo(s string) (string, error) { return validarTexto(s, maxTitulo) }

// NomeArquivo keeps only the base name of the file the client sent (some browsers
// send the whole path) and validates it like a title, up to 255 characters. It is
// shown in lists and in the download, never used as the storage key.
func NomeArquivo(s string) (string, error) {
	if i := strings.LastIndexAny(s, `/\`); i >= 0 {
		s = s[i+1:]
	}
	s, err := validarTexto(s, maxNomeArquivo)
	if err != nil {
		return "", err
	}
	if s == "." || s == ".." {
		return "", ErrDadosInvalidos
	}
	return s, nil
}

func validarTexto(s string, limite int) (string, error) {
	s = strings.TrimSpace(s)
	if s == "" || !utf8.ValidString(s) || utf8.RuneCountInString(s) > limite {
		return "", ErrDadosInvalidos
	}
	// Controle (Cc) e formato invisível (Cf: bidi, largura zero, BOM): um nome com
	// U+202E mostra "fdp.exe" como "exe.pdf".
	if strings.IndexFunc(s, func(r rune) bool { return unicode.IsControl(r) || unicode.Is(unicode.Cf, r) }) >= 0 {
		return "", ErrDadosInvalidos
	}
	return s, nil
}

const (
	// maxEntradasZip and maxDescompactado bound what a DOCX, PPTX or XLSX may hold,
	// so a zip bomb is refused before anything (a worker, a viewer) opens it.
	maxEntradasZip   = 2000
	maxDescompactado = 512 << 20
)

// partePrincipal is the part every OOXML file of that type has.
var partePrincipal = map[string]string{
	tiposPermitidos[".docx"].mime: "word/document.xml",
	tiposPermitidos[".pptx"].mime: "ppt/presentation.xml",
	tiposPermitidos[".xlsx"].mime: "xl/workbook.xml",
}

// extensoesProibidasNoZip are executables and scripts that have no place inside an
// Office document.
var extensoesProibidasNoZip = []string{
	".exe", ".dll", ".com", ".scr", ".msi", ".bat", ".cmd", ".ps1", ".vbs", ".js", ".jar", ".sh",
}

// ValidarConteudo checks the whole file after DetectarTipo. DOCX, PPTX and XLSX
// must be OOXML: [Content_Types].xml and the main part of the type, no macros
// (vbaProject.bin), no executables, no absolute or ".." paths, at most 2000
// entries and 512 MiB uncompressed. PDF and images need only the signature.
func ValidarConteudo(tipo string, r io.ReaderAt, tamanho int64) error {
	principal, ok := partePrincipal[tipo]
	if !ok {
		return nil
	}
	zr, err := zip.NewReader(r, tamanho)
	if err != nil {
		return ErrTipoNaoPermitido
	}
	if len(zr.File) > maxEntradasZip {
		return ErrTipoNaoPermitido
	}
	var total uint64
	temTipos, temPrincipal := false, false
	for _, f := range zr.File {
		nome := strings.ReplaceAll(f.Name, `\`, "/")
		lower := strings.ToLower(nome)
		if strings.HasPrefix(nome, "/") || strings.Contains(nome, ":") || slices.Contains(strings.Split(nome, "/"), "..") ||
			path.Base(lower) == "vbaproject.bin" {
			return ErrTipoNaoPermitido
		}
		for _, ext := range extensoesProibidasNoZip {
			if strings.HasSuffix(lower, ext) {
				return ErrTipoNaoPermitido
			}
		}
		total += f.UncompressedSize64
		if total > maxDescompactado {
			return ErrTipoNaoPermitido
		}
		temTipos = temTipos || nome == "[Content_Types].xml"
		temPrincipal = temPrincipal || nome == principal
	}
	if !temTipos || !temPrincipal {
		return ErrTipoNaoPermitido
	}
	return nil
}
