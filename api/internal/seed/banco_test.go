package seed_test

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/seed"
)

// O seed só aceita banco local ou o serviço "postgres" do Compose de dev (decisão I2).
func TestValidarBancoAceitaLocal(t *testing.T) {
	for _, url := range []string{
		"postgres://u:p@localhost:5432/db?sslmode=disable",
		"postgresql://u:p@localhost/db",
		"postgres://u:p@LOCALHOST:5432/db",
		"postgres://u:p@127.0.0.1:5432/db",
		"postgres://u:p@127.10.0.1/db",
		"postgres://u:p@[::1]:5432/db",
		"postgres://u:p@postgres:5432/db?sslmode=disable",
		"postgres://u:p@localhost,postgres/db",
	} {
		if err := seed.ValidarBanco(url); err != nil {
			t.Errorf("%s: recusado: %v", url, err)
		}
	}
}

func TestValidarBancoRecusaRemoto(t *testing.T) {
	const senha = "senha-do-banco-que-nao-pode-vazar"
	for nome, url := range map[string]string{
		"nome remoto":              "postgres://u:" + senha + "@db.example.com:5432/db",
		"IP de rede privada":       "postgres://u:" + senha + "@10.0.0.5:5432/db",
		"IP público":               "postgres://u:" + senha + "@203.0.113.7/db",
		"IPv6 fora do loopback":    "postgres://u:" + senha + "@[2001:db8::1]/db",
		"todas as interfaces":      "postgres://u:" + senha + "@0.0.0.0/db",
		"sufixo parecido":          "postgres://u:" + senha + "@localhost.example.com/db",
		"prefixo parecido":         "postgres://u:" + senha + "@postgres.example.com/db",
		"localhost com ponto":      "postgres://u:" + senha + "@localhost./db",
		"um dos hosts é remoto":    "postgres://u:" + senha + "@localhost,db.example.com/db",
		"host na query string":     "postgres://u:" + senha + "@localhost/db?host=db.example.com",
		"socket unix":              "postgres://u:" + senha + "@/db?host=/var/run/postgresql",
		"URL inválida":             "postgres://u:" + senha + "@local host:x/db",
		"vazia":                    "",
		"host na query (postgres)": "postgres://u:" + senha + "@postgres/db?host=10.0.0.5",
	} {
		t.Run(nome, func(t *testing.T) {
			err := seed.ValidarBanco(url)
			if !errors.Is(err, seed.ErrBanco) {
				t.Fatalf("err = %v, quer ErrBanco", err)
			}
			if strings.Contains(err.Error(), senha) {
				t.Fatal("a mensagem de erro contém a senha do banco")
			}
		})
	}
}

// Hosts vindos de fora da URL (variável PGHOST, arquivo de serviço) contam como
// os da URL: a trava usa o mesmo parser da conexão.
func TestValidarBancoRecusaHostDeFora(t *testing.T) {
	t.Run("PGHOST remoto e URL sem host", func(t *testing.T) {
		t.Setenv("PGHOST", "db.example.com")
		if err := seed.ValidarBanco("postgres://u:p@/db"); !errors.Is(err, seed.ErrBanco) {
			t.Fatalf("err = %v, quer ErrBanco", err)
		}
	})
	t.Run("arquivo de serviço remoto", func(t *testing.T) {
		arq := filepath.Join(t.TempDir(), "pg_service.conf")
		if err := os.WriteFile(arq, []byte("[remoto]\nhost=db.example.com\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		url := "postgres://u:p@/db?servicefile=" + filepath.ToSlash(arq) + "&service=remoto"
		if err := seed.ValidarBanco(url); !errors.Is(err, seed.ErrBanco) {
			t.Fatalf("err = %v, quer ErrBanco", err)
		}
	})
}

func TestValidarBancoListasEHostaddr(t *testing.T) {
	for nome, c := range map[string]struct {
		url    string
		aceita bool
	}{
		"remoto primeiro na lista": {"postgres://u:p@db.example.com,localhost/db", false},
		"lista na query":           {"postgres://u:p@localhost/db?host=localhost,db.example.com", false},
		"hostaddr remoto":          {"postgres://u:p@localhost/db?hostaddr=10.0.0.5", false},
		"hostaddr local":           {"postgres://u:p@localhost/db?hostaddr=127.0.0.1", false},
		"IPv4 mapeado em IPv6":     {"postgres://u:p@[::ffff:127.0.0.1]/db", true},
		"POSTGRES maiúsculo":       {"postgres://u:p@POSTGRES/db", true},
	} {
		t.Run(nome, func(t *testing.T) {
			err := seed.ValidarBanco(c.url)
			if c.aceita && err != nil {
				t.Fatalf("recusado: %v", err)
			}
			if !c.aceita && !errors.Is(err, seed.ErrBanco) {
				t.Fatalf("err = %v, quer ErrBanco", err)
			}
		})
	}
}
