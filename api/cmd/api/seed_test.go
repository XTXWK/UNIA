package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/seed"
)

// O seed recusa o ambiente (e a senha) antes de abrir qualquer conexão com o banco.
func TestSeedDevRecusaAntesDeConectar(t *testing.T) {
	casos := map[string]struct {
		vars    map[string]string
		wantErr error
	}{
		"APP_ENV ausente": {map[string]string{"SEED_SENHA_DEV": "senha-de-teste-123"}, seed.ErrAmbiente},
		"producao":        {map[string]string{"APP_ENV": "producao", "SEED_SENHA_DEV": "senha-de-teste-123"}, seed.ErrAmbiente},
		"sem senha":       {map[string]string{"APP_ENV": "desenvolvimento"}, seed.ErrSenha},
	}
	for nome, c := range casos {
		t.Run(nome, func(t *testing.T) {
			conectou := false
			conectar := func(context.Context, string) (*pgxpool.Pool, error) {
				conectou = true
				return nil, errors.New("não deveria conectar")
			}
			var out bytes.Buffer
			err := seedDev(func(k string) string { return c.vars[k] }, &out, conectar)
			if !errors.Is(err, c.wantErr) {
				t.Fatalf("err = %v, quer %v", err, c.wantErr)
			}
			if conectou {
				t.Fatal("abriu conexão com o banco antes de validar o ambiente")
			}
			if out.Len() != 0 {
				t.Fatalf("saída inesperada: %q", out.String())
			}
		})
	}
}

// Com DATABASE_URL remota, o seed recusa antes de abrir conexão (decisão I2).
func TestSeedDevRecusaBancoRemotoAntesDeConectar(t *testing.T) {
	vars := map[string]string{
		"APP_ENV":        "desenvolvimento",
		"SEED_SENHA_DEV": "senha-de-teste-123",
		"DATABASE_URL":   "postgres://u:p@db.example.com:5432/db?sslmode=disable",
	}
	conectou := false
	conectar := func(context.Context, string) (*pgxpool.Pool, error) {
		conectou = true
		return nil, errors.New("não deveria conectar")
	}
	var out bytes.Buffer
	err := seedDev(func(k string) string { return vars[k] }, &out, conectar)
	if !errors.Is(err, seed.ErrBanco) {
		t.Fatalf("err = %v, quer ErrBanco", err)
	}
	if conectou {
		t.Fatal("abriu conexão com um banco remoto")
	}
	if out.Len() != 0 {
		t.Fatalf("saída inesperada: %q", out.String())
	}
}

// Banco local ou o serviço "postgres" do Compose passam pela trava e chegam a conectar.
func TestSeedDevAceitaBancoLocal(t *testing.T) {
	for _, url := range []string{
		"postgres://u:p@localhost:5432/db?sslmode=disable",
		"postgres://u:p@127.0.0.1:5432/db?sslmode=disable",
		"postgres://u:p@postgres:5432/db?sslmode=disable",
	} {
		vars := map[string]string{
			"APP_ENV":        "desenvolvimento",
			"SEED_SENHA_DEV": "senha-de-teste-123",
			"DATABASE_URL":   url,
		}
		conectou := false
		conectar := func(context.Context, string) (*pgxpool.Pool, error) {
			conectou = true
			return nil, errors.New("falha simulada")
		}
		err := seedDev(func(k string) string { return vars[k] }, io.Discard, conectar)
		if errors.Is(err, seed.ErrBanco) {
			t.Fatalf("%s: recusado pela trava: %v", url, err)
		}
		if !conectou {
			t.Fatalf("%s: não tentou conectar", url)
		}
	}
}

// Com o ambiente certo, uma falha depois da validação (aqui, ao conectar) não
// devolve nem imprime a senha.
func TestSeedDevFalhaSemVazarSenha(t *testing.T) {
	const senha = "senha-de-teste-que-nao-pode-vazar"
	vars := map[string]string{
		"APP_ENV":        "desenvolvimento",
		"SEED_SENHA_DEV": senha,
		"DATABASE_URL":   "postgres://u:p@127.0.0.1:1/db?sslmode=disable",
	}
	conectar := func(context.Context, string) (*pgxpool.Pool, error) {
		return nil, errors.New("falha simulada com " + senha)
	}
	var out bytes.Buffer
	err := seedDev(func(k string) string { return vars[k] }, &out, conectar)
	if err == nil {
		t.Fatal("esperava erro")
	}
	if strings.Contains(err.Error(), senha) || strings.Contains(out.String(), senha) {
		t.Fatalf("senha vazou: err=%q out=%q", err, out.String())
	}
}

// APP_ENV é conferido antes do banco: ambiente errado com URL remota responde
// ErrAmbiente, sem conectar.
func TestSeedDevAmbienteAntesDoBanco(t *testing.T) {
	vars := map[string]string{
		"APP_ENV":        "producao",
		"SEED_SENHA_DEV": "senha-de-teste-123",
		"DATABASE_URL":   "postgres://u:p@db.example.com/db",
	}
	conectar := func(context.Context, string) (*pgxpool.Pool, error) {
		t.Fatal("não deveria conectar")
		return nil, nil
	}
	err := seedDev(func(k string) string { return vars[k] }, io.Discard, conectar)
	if !errors.Is(err, seed.ErrAmbiente) {
		t.Fatalf("err = %v, quer ErrAmbiente", err)
	}
}

// A conexão recebe exatamente a URL que passou pela trava.
func TestSeedDevConectaNaURLValidada(t *testing.T) {
	const url = "postgres://u:p@postgres:5432/db?sslmode=disable"
	vars := map[string]string{
		"APP_ENV":        "desenvolvimento",
		"SEED_SENHA_DEV": "senha-de-teste-123",
		"DATABASE_URL":   url,
	}
	var recebida string
	conectar := func(_ context.Context, u string) (*pgxpool.Pool, error) {
		recebida = u
		return nil, errors.New("falha simulada")
	}
	_ = seedDev(func(k string) string { return vars[k] }, io.Discard, conectar)
	if recebida != url {
		t.Fatalf("conectou em %q, quer %q", recebida, url)
	}
}
