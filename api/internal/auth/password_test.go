package auth_test

import (
	"strings"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
)

func TestHashPasswordUsesArgon2id(t *testing.T) {
	const senha = "senha-ficticia-123"
	h, err := auth.HashPassword(senha)
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	// Parâmetros mínimos da OWASP: m=19 MiB, t=2, p=1.
	if !strings.HasPrefix(h, "$argon2id$v=19$m=19456,t=2,p=1$") {
		t.Fatalf("hash should be PHC argon2id with OWASP params, got %q", h)
	}
	if strings.Contains(h, senha) {
		t.Fatal("hash must not contain the password")
	}
	h2, _ := auth.HashPassword(senha)
	if h == h2 {
		t.Fatal("two hashes of the same password must differ (random salt)")
	}
}

func TestVerifyPassword(t *testing.T) {
	h, err := auth.HashPassword("senha-ficticia-123")
	if err != nil {
		t.Fatalf("HashPassword: %v", err)
	}
	ok, err := auth.VerifyPassword(h, "senha-ficticia-123")
	if err != nil || !ok {
		t.Fatalf("right password: ok=%v err=%v", ok, err)
	}
	ok, err = auth.VerifyPassword(h, "senha-errada-1234")
	if err != nil || ok {
		t.Fatalf("wrong password: ok=%v err=%v", ok, err)
	}
	for _, bad := range []string{"", "$argon2id$", "$bcrypt$v=1$x$y$z", "$argon2id$v=19$m=99999999,t=2,p=1$c2FsdA$aGFzaA"} {
		if ok, err := auth.VerifyPassword(bad, "x"); ok || err == nil {
			t.Errorf("malformed hash %q: ok=%v err=%v", bad, ok, err)
		}
	}
}
