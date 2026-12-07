package armazenamento

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/url"
	"sync"
	"time"
)

// Memoria is an in-memory Armazenamento for tests. It records every signed link,
// so a test can prove that a denied request never reached the storage.
type Memoria struct {
	mu         sync.Mutex
	objetos    map[string]Objeto
	links      []PedidoLink
	falhaEnvio error
}

// Objeto is a stored file.
type Objeto struct {
	Tipo  string
	Dados []byte
}

// PedidoLink is one call to LinkDownload.
type PedidoLink struct {
	Chave, NomeArquivo, Tipo string
	Validade                 time.Duration
}

var _ Armazenamento = (*Memoria)(nil)

// NewMemoria returns an empty Memoria.
func NewMemoria() *Memoria { return &Memoria{objetos: map[string]Objeto{}} }

// FalharEnvio makes every later Enviar return err (nil to stop failing).
func (m *Memoria) FalharEnvio(err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.falhaEnvio = err
}

// Enviar implements Armazenamento.
func (m *Memoria) Enviar(_ context.Context, chave, tipo string, r io.Reader, tamanho int64) error {
	m.mu.Lock()
	falha := m.falhaEnvio
	m.mu.Unlock()
	if falha != nil {
		return falha
	}
	var buf bytes.Buffer
	n, err := io.Copy(&buf, io.LimitReader(r, tamanho+1))
	if err != nil {
		return err
	}
	if n != tamanho {
		return fmt.Errorf("armazenamento: %d bytes, want %d", n, tamanho)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objetos[chave] = Objeto{Tipo: tipo, Dados: buf.Bytes()}
	return nil
}

// Remover implements Armazenamento.
func (m *Memoria) Remover(_ context.Context, chave string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.objetos, chave)
	return nil
}

// LinkDownload implements Armazenamento.
func (m *Memoria) LinkDownload(_ context.Context, chave, nomeArquivo, tipo string, validade time.Duration) (string, error) {
	if validade <= 0 {
		return "", errors.New("armazenamento: validade inválida")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.links = append(m.links, PedidoLink{Chave: chave, NomeArquivo: nomeArquivo, Tipo: tipo, Validade: validade})
	return "https://armazenamento.invalid/" + chave + "?validade=" + url.QueryEscape(validade.String()), nil
}

// Objetos returns a copy of the stored objects by key.
func (m *Memoria) Objetos() map[string]Objeto {
	m.mu.Lock()
	defer m.mu.Unlock()
	return maps.Clone(m.objetos)
}

// Links returns the signed-link requests, in order.
func (m *Memoria) Links() []PedidoLink {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]PedidoLink(nil), m.links...)
}
