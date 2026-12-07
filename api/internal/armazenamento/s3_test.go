package armazenamento_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/armazenamento"
)

func TestContentDisposition(t *testing.T) {
	casos := map[string]string{
		"aula.pdf":        `attachment; filename="aula.pdf"; filename*=UTF-8''aula.pdf`,
		"Frações 1.pdf":   `attachment; filename="Fra__es 1.pdf"; filename*=UTF-8''Fra%C3%A7%C3%B5es%201.pdf`,
		`a"b\c;d.pdf`:     `attachment; filename="a_b_c;d.pdf"; filename*=UTF-8''a%22b%5Cc%3Bd.pdf`,
		"x\r\nSet: y.pdf": `attachment; filename="x__Set: y.pdf"; filename*=UTF-8''x%0D%0ASet%3A%20y.pdf`,
	}
	for in, want := range casos {
		if got := armazenamento.ContentDisposition(in); got != want {
			t.Errorf("ContentDisposition(%q) = %s, want %s", in, got, want)
		}
	}
}

// novoS3 conecta ao MinIO de TEST_S3_ENDPOINT (pulado sem ele; no CI sempre roda)
// e cria um bucket descartável.
func novoS3(t *testing.T) *armazenamento.S3 {
	t.Helper()
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	if endpoint == "" {
		t.Skip("TEST_S3_ENDPOINT não definido; teste com MinIO real pulado (no CI ele sempre roda)")
	}
	ak, sk := os.Getenv("TEST_S3_ACCESS_KEY"), os.Getenv("TEST_S3_SECRET_KEY")
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	bucket := "teste-" + hex.EncodeToString(b)
	s, err := armazenamento.NewS3(armazenamento.ConfigS3{
		Endpoint: endpoint, PublicEndpoint: "http://" + endpoint, AccessKey: ak, SecretKey: sk,
		Bucket: bucket, Region: "us-east-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := s.GarantirBucket(ctx, "us-east-1"); err != nil {
		t.Fatalf("GarantirBucket: %v", err)
	}
	if err := s.GarantirBucket(ctx, "us-east-1"); err != nil {
		t.Fatalf("GarantirBucket de novo: %v", err)
	}
	t.Cleanup(func() {
		c, err := minio.New(endpoint, &minio.Options{Creds: credentials.NewStaticV4(ak, sk, ""), Region: "us-east-1"})
		if err != nil {
			return
		}
		for o := range c.ListObjects(ctx, bucket, minio.ListObjectsOptions{Recursive: true}) {
			_ = c.RemoveObject(ctx, bucket, o.Key, minio.RemoveObjectOptions{})
		}
		_ = c.RemoveBucket(ctx, bucket)
	})
	return s
}

func get(t *testing.T, url string) (int, http.Header, []byte) {
	t.Helper()
	resp, err := http.Get(url) //nolint:noctx // teste
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, body
}

// Critério: guardado no armazenamento S3; o link assinado baixa como anexo e expira.
func TestS3LinkAssinadoExpira(t *testing.T) {
	s := novoS3(t)
	ctx := context.Background()
	conteudo := []byte("%PDF-1.7\nconteúdo fictício\n")
	const chave = "materiais/0123456789abcdef0123456789abcdef"
	if err := s.Enviar(ctx, chave, "application/pdf", bytes.NewReader(conteudo), int64(len(conteudo))); err != nil {
		t.Fatalf("Enviar: %v", err)
	}

	url, err := s.LinkDownload(ctx, chave, "Frações 1.pdf", "application/pdf", 2*time.Second)
	if err != nil {
		t.Fatalf("LinkDownload: %v", err)
	}
	code, h, body := get(t, url)
	if code != 200 || !bytes.Equal(body, conteudo) {
		t.Fatalf("download na hora: %d %q", code, body)
	}
	if cd := h.Get("Content-Disposition"); !strings.HasPrefix(cd, "attachment;") || !strings.Contains(cd, "Fra%C3%A7%C3%B5es") {
		t.Errorf("Content-Disposition = %q", cd)
	}
	if ct := h.Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("Content-Type = %q", ct)
	}

	// Assinatura adulterada, ou cabeçalho de resposta trocado: recusado.
	adulterado := strings.Replace(url, "X-Amz-Signature=", "X-Amz-Signature=0", 1)
	if code, _, _ := get(t, adulterado); code != 403 {
		t.Errorf("assinatura adulterada: %d, want 403", code)
	}
	inline := strings.Replace(url, "response-content-disposition=attachment", "response-content-disposition=inline", 1)
	if code, _, _ := get(t, inline); code != 403 {
		t.Errorf("disposition trocado para inline: %d, want 403", code)
	}
	// Sem assinatura nenhuma (bucket privado): recusado.
	semAssinatura := url[:strings.IndexByte(url, '?')]
	if code, _, _ := get(t, semAssinatura); code != 403 {
		t.Errorf("sem assinatura: %d, want 403", code)
	}

	time.Sleep(3 * time.Second)
	if code, _, _ := get(t, url); code != 403 {
		t.Errorf("link vencido: %d, want 403", code)
	}

	if err := s.Remover(ctx, chave); err != nil {
		t.Fatalf("Remover: %v", err)
	}
	url, _ = s.LinkDownload(ctx, chave, "a.pdf", "application/pdf", time.Minute)
	if code, _, _ := get(t, url); code != 404 {
		t.Errorf("depois de remover: %d, want 404", code)
	}
}

func TestS3ValidadeForaDoLimite(t *testing.T) {
	s, err := armazenamento.NewS3(armazenamento.ConfigS3{
		Endpoint: "localhost:9", PublicEndpoint: "http://localhost:9", AccessKey: "a", SecretKey: "b", Bucket: "x", Region: "us-east-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range []time.Duration{0, 500 * time.Millisecond, 8 * 24 * time.Hour} {
		if _, err := s.LinkDownload(context.Background(), "k", "a.pdf", "application/pdf", v); err == nil {
			t.Errorf("validade %v aceita", v)
		}
	}
}

// Revisão de segurança: um bucket que já existe com política anônima impede a subida.
func TestS3BucketPublicoImpedeSubida(t *testing.T) {
	s := novoS3(t)
	ctx := context.Background()
	endpoint := os.Getenv("TEST_S3_ENDPOINT")
	c, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(os.Getenv("TEST_S3_ACCESS_KEY"), os.Getenv("TEST_S3_SECRET_KEY"), ""),
		Region: "us-east-1",
	})
	if err != nil {
		t.Fatal(err)
	}
	bucket := s.Bucket()
	politica := `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"AWS":["*"]},` +
		`"Action":["s3:GetObject"],"Resource":["arn:aws:s3:::` + bucket + `/*"]}]}`
	if err := c.SetBucketPolicy(ctx, bucket, politica); err != nil {
		t.Fatalf("SetBucketPolicy: %v", err)
	}
	if err := s.GarantirBucket(ctx, "us-east-1"); err == nil {
		t.Error("GarantirBucket aceitou bucket com política anônima")
	}
}
