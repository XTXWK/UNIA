// Package armazenamento hides the S3-compatible object storage (MinIO in
// development) behind an interface. It knows nothing about authorization: callers
// check the policy before asking for a download link.
package armazenamento

import (
	"context"
	"io"
	"time"
)

// Armazenamento stores files by key and signs short-lived download links.
type Armazenamento interface {
	// Enviar stores exactly tamanho bytes from r under chave, with content type tipo.
	Enviar(ctx context.Context, chave, tipo string, r io.Reader, tamanho int64) error
	// Remover deletes the object; removing a missing object is not an error.
	Remover(ctx context.Context, chave string) error
	// LinkDownload signs a GET link valid for validade. The download comes as an
	// attachment named nomeArquivo with content type tipo, never rendered inline.
	LinkDownload(ctx context.Context, chave, nomeArquivo, tipo string, validade time.Duration) (string, error)
}
