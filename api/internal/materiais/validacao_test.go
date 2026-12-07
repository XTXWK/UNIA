package materiais_test

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
)

// Inícios de arquivo reais (assinaturas) usados nos testes.
var (
	inicioPDF  = []byte("%PDF-1.7\n%\xe2\xe3\xcf\xd3\n1 0 obj\n")
	inicioPNG  = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")
	inicioJPEG = []byte("\xff\xd8\xff\xe0\x00\x10JFIF\x00")
	inicioZIP  = []byte("PK\x03\x04\x14\x00\x06\x00\x08\x00")
	inicioEXE  = []byte("MZ\x90\x00\x03\x00\x00\x00\x04\x00")
	inicioHTML = []byte("<!DOCTYPE html><script>alert(1)</script>")
)

// Critério: limite de tipo. O tipo vem da extensão E dos bytes do arquivo; o tipo
// declarado pelo cliente não entra.
func TestDetectarTipo(t *testing.T) {
	aceitos := []struct {
		nome   string
		inicio []byte
		tipo   string
	}{
		{"aula.pdf", inicioPDF, "application/pdf"},
		{"AULA.PDF", inicioPDF, "application/pdf"},
		{"grafico.png", inicioPNG, "image/png"},
		{"foto.jpg", inicioJPEG, "image/jpeg"},
		{"foto.jpeg", inicioJPEG, "image/jpeg"},
		{"lista.docx", inicioZIP, "application/vnd.openxmlformats-officedocument.wordprocessingml.document"},
		{"slides.pptx", inicioZIP, "application/vnd.openxmlformats-officedocument.presentationml.presentation"},
		{"notas.xlsx", inicioZIP, "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet"},
	}
	for _, c := range aceitos {
		got, err := materiais.DetectarTipo(c.nome, c.inicio)
		if err != nil || got != c.tipo {
			t.Errorf("DetectarTipo(%q) = %q, %v; want %q", c.nome, got, err, c.tipo)
		}
	}
	recusados := []struct {
		nome   string
		inicio []byte
	}{
		{"virus.exe", inicioEXE},
		{"pagina.html", inicioHTML},
		{"script.svg", []byte("<svg onload=alert(1)>")},
		{"sem-extensao", inicioPDF},
		{"falso.pdf", inicioEXE},  // extensão permitida, conteúdo não
		{"falso.pdf", inicioHTML}, // idem
		{"falso.png", inicioPDF},  // conteúdo de outro tipo permitido
		{"falso.docx", inicioPDF},
		{"aula.pdf.exe", inicioPDF},
		{"vazio.pdf", nil},
		{"arquivo.zip", inicioZIP}, // zip solto não está na lista
	}
	for _, c := range recusados {
		if _, err := materiais.DetectarTipo(c.nome, c.inicio); !errors.Is(err, materiais.ErrTipoNaoPermitido) {
			t.Errorf("DetectarTipo(%q): err = %v, want ErrTipoNaoPermitido", c.nome, err)
		}
	}
}

func TestNomeArquivo(t *testing.T) {
	ok := map[string]string{
		"aula.pdf":                        "aula.pdf",
		"  Revisão de frações.pdf  ":      "Revisão de frações.pdf",
		"C:\\Users\\prof\\aula.pdf":       "aula.pdf", // navegador antigo manda o caminho
		"../../etc/aula.pdf":              "aula.pdf",
		strings.Repeat("á", 251) + ".pdf": strings.Repeat("á", 251) + ".pdf",
	}
	for in, want := range ok {
		got, err := materiais.NomeArquivo(in)
		if err != nil || got != want {
			t.Errorf("NomeArquivo(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, in := range []string{
		"", "   ", "..", "/", "a\nb.pdf", "a\x00.pdf", "\u202Efdp.exe", strings.Repeat("a", 252) + ".pdf",
	} {
		if _, err := materiais.NomeArquivo(in); !errors.Is(err, materiais.ErrDadosInvalidos) {
			t.Errorf("NomeArquivo(%q): err = %v, want ErrDadosInvalidos", in, err)
		}
	}
}

func TestValidarTitulo(t *testing.T) {
	if got, err := materiais.ValidarTitulo("  Lista 1 de frações "); err != nil || got != "Lista 1 de frações" {
		t.Errorf("ValidarTitulo = %q, %v", got, err)
	}
	for _, in := range []string{"", "  ", strings.Repeat("a", 201), "a\nb", "\u202Eabc"} {
		if _, err := materiais.ValidarTitulo(in); !errors.Is(err, materiais.ErrDadosInvalidos) {
			t.Errorf("ValidarTitulo(%q): err = %v, want ErrDadosInvalidos", in, err)
		}
	}
}

// zipCom monta um ZIP em memória com as entradas dadas.
func zipCom(t *testing.T, nomes ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, n := range nomes {
		w, err := zw.Create(n)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte("<x/>"))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

// Revisão de segurança: DOCX, PPTX e XLSX precisam ter a estrutura OOXML, sem
// macro, executável, caminho com ".." ou entradas demais.
func TestValidarConteudoOOXML(t *testing.T) {
	docx := zipCom(t, "[Content_Types].xml", "_rels/.rels", "word/document.xml", "word/media/image1.png")
	aceitos := map[string][]byte{
		"lista.docx":  docx,
		"slides.pptx": zipCom(t, "[Content_Types].xml", "ppt/presentation.xml"),
		"notas.xlsx":  zipCom(t, "[Content_Types].xml", "xl/workbook.xml"),
	}
	for nome, c := range aceitos {
		tipo, err := materiais.DetectarTipo(nome, c)
		if err == nil {
			err = materiais.ValidarConteudo(tipo, bytes.NewReader(c), int64(len(c)))
		}
		if err != nil {
			t.Errorf("%s: %v", nome, err)
		}
	}
	muitas := []string{"[Content_Types].xml", "word/document.xml"}
	for i := 0; i < 3000; i++ {
		muitas = append(muitas, fmt.Sprintf("word/x%d.xml", i))
	}
	recusados := map[string][]byte{
		"só exe":            zipCom(t, "a.exe"),
		"sem content types": zipCom(t, "word/document.xml"),
		"docx de planilha":  zipCom(t, "[Content_Types].xml", "xl/workbook.xml"),
		"macro":             zipCom(t, "[Content_Types].xml", "word/document.xml", "word/vbaProject.bin"),
		"executável dentro": zipCom(t, "[Content_Types].xml", "word/document.xml", "word/embeddings/setup.exe"),
		"caminho com ..":    zipCom(t, "[Content_Types].xml", "word/document.xml", "../../evil.xml"),
		"caminho absoluto":  zipCom(t, "[Content_Types].xml", "word/document.xml", "/etc/evil.xml"),
		"entradas demais":   zipCom(t, muitas...),
		"zip truncado":      docx[:len(docx)/2],
	}
	tipoDocx := "application/vnd.openxmlformats-officedocument.wordprocessingml.document"
	for caso, c := range recusados {
		if err := materiais.ValidarConteudo(tipoDocx, bytes.NewReader(c), int64(len(c))); !errors.Is(err, materiais.ErrTipoNaoPermitido) {
			t.Errorf("%s: err = %v, want ErrTipoNaoPermitido", caso, err)
		}
	}
	// PDF e imagens não passam pela checagem de ZIP.
	if err := materiais.ValidarConteudo("application/pdf", bytes.NewReader(inicioPDF), int64(len(inicioPDF))); err != nil {
		t.Errorf("pdf: %v", err)
	}
}
