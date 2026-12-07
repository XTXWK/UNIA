package armazenamento

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"strings"
	"time"

	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

// ConfigS3 are the S3 settings. SecretKey must never be logged.
type ConfigS3 struct {
	// Endpoint (host:port) is where the API sends and deletes objects.
	Endpoint string
	// PublicEndpoint (http(s) URL) is the host signed links point to: the one the
	// browser reaches. Signing happens offline, so it needs no network path.
	PublicEndpoint string
	AccessKey      string
	SecretKey      string
	Bucket         string
	// Region is fixed so signing never asks the server for the bucket location.
	Region string
	UseSSL bool
}

// S3 is the Armazenamento over an S3-compatible service (MinIO in development).
type S3 struct {
	interno *minio.Client
	publico *minio.Client
	bucket  string
}

var _ Armazenamento = (*S3)(nil)

// validadeMaxima is the S3 limit for a presigned link.
const validadeMaxima = 7 * 24 * time.Hour

// NewS3 builds the clients. It makes no request.
func NewS3(cfg ConfigS3) (*S3, error) {
	creds := credentials.NewStaticV4(cfg.AccessKey, cfg.SecretKey, "")
	interno, err := minio.New(cfg.Endpoint, &minio.Options{Creds: creds, Secure: cfg.UseSSL, Region: cfg.Region})
	if err != nil {
		// The minio error may echo the endpoint, never the credentials; keep it generic anyway.
		return nil, errors.New("armazenamento: invalid S3_ENDPOINT")
	}
	u, err := url.Parse(cfg.PublicEndpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, errors.New("armazenamento: invalid S3_PUBLIC_ENDPOINT")
	}
	publico, err := minio.New(u.Host, &minio.Options{Creds: creds, Secure: u.Scheme == "https", Region: cfg.Region})
	if err != nil {
		return nil, errors.New("armazenamento: invalid S3_PUBLIC_ENDPOINT")
	}
	return &S3{interno: interno, publico: publico, bucket: cfg.Bucket}, nil
}

// Bucket is the bucket name.
func (s *S3) Bucket() string { return s.bucket }

// GarantirBucket creates the bucket if it does not exist, private (no anonymous
// policy): objects are reached only through signed links. An existing bucket with
// any bucket policy is refused, so the API does not start over a public bucket.
func (s *S3) GarantirBucket(ctx context.Context, region string) error {
	ok, err := s.interno.BucketExists(ctx, s.bucket)
	if err != nil {
		return fmt.Errorf("armazenamento: check bucket: %w", err)
	}
	if ok {
		// An existing bucket must stay private: with an anonymous policy anyone could
		// fetch (or list) the materials without a signed link.
		politica, err := s.interno.GetBucketPolicy(ctx, s.bucket)
		if err != nil {
			return fmt.Errorf("armazenamento: read bucket policy: %w", err)
		}
		if strings.TrimSpace(politica) != "" {
			return errors.New("armazenamento: o bucket tem política de acesso; ele precisa ser privado")
		}
		return nil
	}
	if err := s.interno.MakeBucket(ctx, s.bucket, minio.MakeBucketOptions{Region: region}); err != nil {
		return fmt.Errorf("armazenamento: create bucket: %w", err)
	}
	return nil
}

// Enviar implements Armazenamento.
func (s *S3) Enviar(ctx context.Context, chave, tipo string, r io.Reader, tamanho int64) error {
	_, err := s.interno.PutObject(ctx, s.bucket, chave, r, tamanho, minio.PutObjectOptions{ContentType: tipo})
	if err != nil {
		return fmt.Errorf("armazenamento: put object: %w", err)
	}
	return nil
}

// Remover implements Armazenamento.
func (s *S3) Remover(ctx context.Context, chave string) error {
	if err := s.interno.RemoveObject(ctx, s.bucket, chave, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("armazenamento: remove object: %w", err)
	}
	return nil
}

// LinkDownload implements Armazenamento. The response headers are part of the
// signature, so the client cannot change them: the file always comes as an
// attachment with the stored type, never rendered by the browser.
func (s *S3) LinkDownload(ctx context.Context, chave, nomeArquivo, tipo string, validade time.Duration) (string, error) {
	if validade < time.Second || validade > validadeMaxima {
		return "", errors.New("armazenamento: validade fora do limite do S3")
	}
	params := url.Values{}
	params.Set("response-content-disposition", ContentDisposition(nomeArquivo))
	params.Set("response-content-type", tipo)
	u, err := s.publico.PresignedGetObject(ctx, s.bucket, chave, validade, params)
	if err != nil {
		return "", fmt.Errorf("armazenamento: presign: %w", err)
	}
	return u.String(), nil
}

// ContentDisposition is the attachment header for nome (RFC 6266): an ASCII
// fallback, where anything outside plain ASCII becomes "_", plus the UTF-8 name
// in filename*.
func ContentDisposition(nome string) string {
	var ascii, utf strings.Builder
	for _, r := range nome {
		if r >= 0x20 && r < 0x7f && r != '"' && r != '\\' {
			ascii.WriteRune(r)
		} else {
			ascii.WriteByte('_')
		}
	}
	for _, b := range []byte(nome) {
		if isAttrChar(b) {
			utf.WriteByte(b)
		} else {
			fmt.Fprintf(&utf, "%%%02X", b)
		}
	}
	return `attachment; filename="` + ascii.String() + `"; filename*=UTF-8''` + utf.String()
}

// isAttrChar reports the RFC 5987 attr-char set, which needs no percent-encoding.
func isAttrChar(b byte) bool {
	switch {
	case b >= 'a' && b <= 'z', b >= 'A' && b <= 'Z', b >= '0' && b <= '9':
		return true
	}
	return strings.IndexByte("!#$&+-.^_`|~", b) >= 0
}
