package auth_test

import (
	"context"
	"errors"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

// Dados fictícios.
const (
	emailProf = "prof.ficticio@example.com"
	userProf  = "prof.ficticio"
	senhaProf = "senha-ficticia-123"
	ipTeste   = "203.0.113.7" // TEST-NET-3
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

type env struct {
	svc   *auth.Service
	mail  *mail.Recorder
	clock *fakeClock
	db    *pgxpool.Pool
}

func newEnv(t *testing.T) *env {
	t.Helper()
	db := testdb.Fresh(t)
	if err := migrate.Up(context.Background(), db, discardLogger()); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	clock := &fakeClock{t: time.Now().UTC().Truncate(time.Microsecond)}
	rec := &mail.Recorder{}
	svc := auth.New(db, rec, auth.Config{
		WebBaseURL:         "http://localhost:3000",
		InviteTTL:          7 * 24 * time.Hour,
		ConfirmTTL:         24 * time.Hour,
		SessionTTL:         7 * 24 * time.Hour,
		SessionIdleTTL:     12 * time.Hour,
		MaxFailuresPerUser: 5,
		MaxFailuresPerIP:   30,
		FailureWindow:      15 * time.Minute,
		ResendWindow:       reenvioJanela,
		MaxResendsPerUser:  reenvioPorConta,
		MaxResendsPerIP:    reenvioPorIP,
		Now:                clock.Now,
	})
	return &env{svc: svc, mail: rec, clock: clock, db: db}
}

var tokenRe = regexp.MustCompile(`#(?:convite|token)=([A-Za-z0-9_-]+)`)

// lastToken extracts the token from the link of the last e-mail sent to "to".
func (e *env) lastToken(t *testing.T, to string) string {
	t.Helper()
	msgs := e.mail.Messages()
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].To != to {
			continue
		}
		m := tokenRe.FindStringSubmatch(msgs[i].Body)
		if m == nil {
			t.Fatalf("e-mail sem link com token: %q", msgs[i].Body)
		}
		return m[1]
	}
	t.Fatalf("nenhum e-mail para %s", to)
	return ""
}

func (e *env) invite(t *testing.T, email string) string {
	t.Helper()
	if err := e.svc.CriarConvite(context.Background(), email); err != nil {
		t.Fatalf("CriarConvite: %v", err)
	}
	return e.lastToken(t, email)
}

// registerConfirmed runs invite → cadastro → confirmação and returns nothing; the
// user can log in afterwards.
func (e *env) registerConfirmed(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	conv := e.invite(t, emailProf)
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("Cadastrar: %v", err)
	}
	if err := e.svc.ConfirmarEmail(ctx, e.lastToken(t, emailProf)); err != nil {
		t.Fatalf("ConfirmarEmail: %v", err)
	}
}

// Critério: sem convite válido não há cadastro.
func TestCadastroSemConviteValido(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, conv := range []string{"", "nao-existe", strings.Repeat("A", 43)} {
		err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf})
		if !errors.Is(err, auth.ErrConviteInvalido) {
			t.Errorf("convite %q: err = %v, want ErrConviteInvalido", conv, err)
		}
	}
	assertUserCount(t, e, 0)
}

// Critério: convite expira.
func TestConviteExpira(t *testing.T) {
	e := newEnv(t)
	conv := e.invite(t, emailProf)
	e.clock.Advance(7*24*time.Hour + time.Second)
	err := e.svc.Cadastrar(context.Background(), auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf})
	if !errors.Is(err, auth.ErrConviteInvalido) {
		t.Fatalf("err = %v, want ErrConviteInvalido", err)
	}
	assertUserCount(t, e, 0)
}

// Critério: convite só vale uma vez.
func TestConviteSoValeUmaVez(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.invite(t, emailProf)
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("primeiro cadastro: %v", err)
	}
	err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: "outro.ficticio", Senha: senhaProf})
	if !errors.Is(err, auth.ErrConviteInvalido) {
		t.Fatalf("segundo uso: err = %v, want ErrConviteInvalido", err)
	}
	assertUserCount(t, e, 1)
}

// Critério: convite só vale uma vez, mesmo com cadastros simultâneos.
func TestConviteSoValeUmaVezConcorrente(t *testing.T) {
	e := newEnv(t)
	conv := e.invite(t, emailProf)
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = e.svc.Cadastrar(context.Background(), auth.Cadastro{
				Convite: conv, Usuario: "prof" + string(rune('a'+i)), Senha: senhaProf,
			})
		}()
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		switch {
		case err == nil:
			ok++
		case !errors.Is(err, auth.ErrConviteInvalido):
			t.Errorf("unexpected err: %v", err)
		}
	}
	if ok != 1 {
		t.Fatalf("%d cadastros passaram, want 1", ok)
	}
	assertUserCount(t, e, 1)
}

// Dados inválidos não consomem o convite.
func TestCadastroDadosInvalidosNaoConsomeConvite(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.invite(t, emailProf)
	cases := []struct {
		c    auth.Cadastro
		want error
	}{
		{auth.Cadastro{Convite: conv, Usuario: userProf, Senha: "curta"}, auth.ErrSenhaFraca},
		{auth.Cadastro{Convite: conv, Usuario: userProf, Senha: strings.Repeat("x", 129)}, auth.ErrSenhaFraca},
		{auth.Cadastro{Convite: conv, Usuario: "a b", Senha: senhaProf}, auth.ErrUsuarioInvalido},
		{auth.Cadastro{Convite: conv, Usuario: "ab", Senha: senhaProf}, auth.ErrUsuarioInvalido},
	}
	for _, tc := range cases {
		if err := e.svc.Cadastrar(ctx, tc.c); !errors.Is(err, tc.want) {
			t.Errorf("%+v: err = %v, want %v", tc.c, err, tc.want)
		}
	}
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("cadastro válido depois de erros: %v", err)
	}
}

// Nome de usuário já usado não consome o convite.
func TestCadastroUsuarioIndisponivel(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerConfirmed(t)
	conv := e.invite(t, "outra.ficticia@example.com")
	err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: strings.ToUpper(userProf), Senha: senhaProf})
	if !errors.Is(err, auth.ErrUsuarioIndisponivel) {
		t.Fatalf("err = %v, want ErrUsuarioIndisponivel", err)
	}
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: "outra.ficticia", Senha: senhaProf}); err != nil {
		t.Fatalf("convite deveria continuar valendo: %v", err)
	}
}

// Critério: senha guardada com hash forte.
func TestSenhaGuardadaComArgon2id(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	var h string
	if err := e.db.QueryRow(context.Background(), `SELECT senha_hash FROM usuarios`).Scan(&h); err != nil {
		t.Fatalf("select: %v", err)
	}
	if !strings.HasPrefix(h, "$argon2id$") || strings.Contains(h, senhaProf) {
		t.Fatalf("senha_hash = %q", h)
	}
}

// Critério: tokens não ficam no banco em claro.
func TestTokensGuardadosSoComoHash(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.invite(t, emailProf)
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("Cadastrar: %v", err)
	}
	conf := e.lastToken(t, emailProf)
	var dump string
	err := e.db.QueryRow(ctx, `SELECT
		(SELECT string_agg(encode(token_hash,'escape'), ',') FROM convites) || '|' ||
		(SELECT string_agg(encode(token_hash,'escape'), ',') FROM confirmacoes_email)`).Scan(&dump)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if strings.Contains(dump, conv) || strings.Contains(dump, conf) {
		t.Fatal("token em claro no banco")
	}
}

// Critério: e-mail de confirmação obrigatório antes do primeiro login.
func TestLoginExigeEmailConfirmado(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.invite(t, emailProf)
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("Cadastrar: %v", err)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); !errors.Is(err, auth.ErrEmailNaoConfirmado) {
		t.Fatalf("antes de confirmar: err = %v, want ErrEmailNaoConfirmado", err)
	}
	conf := e.lastToken(t, emailProf)
	if err := e.svc.ConfirmarEmail(ctx, conf); err != nil {
		t.Fatalf("ConfirmarEmail: %v", err)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); err != nil {
		t.Fatalf("depois de confirmar: %v", err)
	}
	if err := e.svc.ConfirmarEmail(ctx, conf); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("token reusado: err = %v, want ErrTokenInvalido", err)
	}
}

func TestConfirmacaoExpira(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	conv := e.invite(t, emailProf)
	if err := e.svc.Cadastrar(ctx, auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("Cadastrar: %v", err)
	}
	e.clock.Advance(24*time.Hour + time.Second)
	if err := e.svc.ConfirmarEmail(ctx, e.lastToken(t, emailProf)); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("err = %v, want ErrTokenInvalido", err)
	}
	if err := e.svc.ConfirmarEmail(ctx, "nao-existe"); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("token inexistente: err = %v", err)
	}
}

// Critério: login não revela se o usuário existe.
func TestLoginNaoRevelaUsuario(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()
	_, errSenha := e.svc.Entrar(ctx, userProf, "senha-errada-1234", ipTeste)
	_, errUser := e.svc.Entrar(ctx, "nao.existe", "senha-errada-1234", ipTeste)
	if !errors.Is(errSenha, auth.ErrCredenciais) || !errors.Is(errUser, auth.ErrCredenciais) {
		t.Fatalf("errSenha=%v errUser=%v, both want ErrCredenciais", errSenha, errUser)
	}
	if errSenha.Error() != errUser.Error() {
		t.Fatalf("mensagens diferentes: %q vs %q", errSenha, errUser)
	}
}

// Critério: há limite de tentativas (por usuário, também para usuário inexistente).
func TestLimiteDeTentativasPorUsuario(t *testing.T) {
	for _, user := range []string{userProf, "nao.existe"} {
		t.Run(user, func(t *testing.T) {
			e := newEnv(t)
			e.registerConfirmed(t)
			ctx := context.Background()
			for i := range 5 {
				if _, err := e.svc.Entrar(ctx, user, "senha-errada-1234", ipTeste); !errors.Is(err, auth.ErrCredenciais) {
					t.Fatalf("tentativa %d: err = %v", i+1, err)
				}
			}
			// Bloqueado, até com a senha certa.
			if _, err := e.svc.Entrar(ctx, user, senhaProf, ipTeste); !errors.Is(err, auth.ErrMuitasTentativas) {
				t.Fatalf("6ª tentativa: err = %v, want ErrMuitasTentativas", err)
			}
			// Maiúsculas não contornam o limite.
			if _, err := e.svc.Entrar(ctx, strings.ToUpper(user), senhaProf, "198.51.100.1"); !errors.Is(err, auth.ErrMuitasTentativas) {
				t.Fatalf("variação de caixa: err = %v, want ErrMuitasTentativas", err)
			}
			e.clock.Advance(15*time.Minute + time.Second)
			_, err := e.svc.Entrar(ctx, user, senhaProf, ipTeste)
			want := auth.ErrCredenciais
			if user == userProf {
				want = nil
			}
			if !errors.Is(err, want) {
				t.Fatalf("depois da janela: err = %v, want %v", err, want)
			}
		})
	}
}

func TestLimiteDeTentativasPorIP(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()
	for i := range 30 {
		user := "nao.existe" + string(rune('a'+i%26)) + string(rune('a'+i/26))
		if _, err := e.svc.Entrar(ctx, user, "senha-errada-1234", ipTeste); !errors.Is(err, auth.ErrCredenciais) {
			t.Fatalf("tentativa %d: err = %v", i+1, err)
		}
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); !errors.Is(err, auth.ErrMuitasTentativas) {
		t.Fatalf("IP deveria estar bloqueado: err = %v", err)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, "198.51.100.1"); err != nil {
		t.Fatalf("outro IP deveria entrar: %v", err)
	}
}

func TestLoginComSucessoZeraFalhasDoUsuario(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()
	for range 4 {
		_, _ = e.svc.Entrar(ctx, userProf, "senha-errada-1234", ipTeste)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); err != nil {
		t.Fatalf("login: %v", err)
	}
	for range 4 {
		_, _ = e.svc.Entrar(ctx, userProf, "senha-errada-1234", ipTeste)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); err != nil {
		t.Fatalf("falhas antigas não deveriam contar: %v", err)
	}
}

// Critério: sessão revogada deixa de valer na próxima requisição.
func TestSessaoRevogadaDeixaDeValer(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()
	s, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste)
	if err != nil {
		t.Fatalf("Entrar: %v", err)
	}
	u, err := e.svc.Autenticar(ctx, s.Token)
	if err != nil || u.Usuario != userProf || u.Email != emailProf {
		t.Fatalf("Autenticar: u=%+v err=%v", u, err)
	}
	if err := e.svc.Sair(ctx, s.Token); err != nil {
		t.Fatalf("Sair: %v", err)
	}
	if _, err := e.svc.Autenticar(ctx, s.Token); !errors.Is(err, auth.ErrSessaoInvalida) {
		t.Fatalf("depois de sair: err = %v, want ErrSessaoInvalida", err)
	}
}

func TestSessaoRevogadaNoBancoDeixaDeValer(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()
	s, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste)
	if err != nil {
		t.Fatalf("Entrar: %v", err)
	}
	if _, err := e.db.Exec(ctx, `UPDATE sessoes SET revogada_em = now()`); err != nil {
		t.Fatalf("revogar: %v", err)
	}
	if _, err := e.svc.Autenticar(ctx, s.Token); !errors.Is(err, auth.ErrSessaoInvalida) {
		t.Fatalf("err = %v, want ErrSessaoInvalida", err)
	}
}

func TestSessaoExpiraPorOciosidadeEAbsoluta(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()

	s, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste)
	if err != nil {
		t.Fatalf("Entrar: %v", err)
	}
	e.clock.Advance(12*time.Hour + time.Second)
	if _, err := e.svc.Autenticar(ctx, s.Token); !errors.Is(err, auth.ErrSessaoInvalida) {
		t.Fatalf("ociosa: err = %v", err)
	}

	s, err = e.svc.Entrar(ctx, userProf, senhaProf, ipTeste)
	if err != nil {
		t.Fatalf("Entrar: %v", err)
	}
	// Uso a cada 11 h mantém a sessão viva até o limite absoluto de 7 dias.
	for elapsed := time.Duration(0); elapsed+11*time.Hour < 7*24*time.Hour; elapsed += 11 * time.Hour {
		e.clock.Advance(11 * time.Hour)
		if _, err := e.svc.Autenticar(ctx, s.Token); err != nil {
			t.Fatalf("uso em %v: %v", elapsed+11*time.Hour, err)
		}
	}
	e.clock.Advance(11 * time.Hour)
	if _, err := e.svc.Autenticar(ctx, s.Token); !errors.Is(err, auth.ErrSessaoInvalida) {
		t.Fatalf("absoluta: err = %v", err)
	}
}

func TestCadaLoginGeraTokenNovo(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	ctx := context.Background()
	a, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste)
	if err != nil {
		t.Fatalf("Entrar: %v", err)
	}
	b, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste)
	if err != nil {
		t.Fatalf("Entrar: %v", err)
	}
	if a.Token == b.Token || len(a.Token) < 43 {
		t.Fatalf("tokens devem ser novos e longos: %q %q", a.Token, b.Token)
	}
}

func TestConviteRecusaEmailInvalidoOuJaCadastrado(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	for _, bad := range []string{"", "sem-arroba", "Nome <a@example.com>", "a@example.com\r\nBcc: b@example.com"} {
		if err := e.svc.CriarConvite(ctx, bad); !errors.Is(err, auth.ErrEmailInvalido) {
			t.Errorf("email %q: err = %v, want ErrEmailInvalido", bad, err)
		}
	}
	e.registerConfirmed(t)
	if err := e.svc.CriarConvite(ctx, strings.ToUpper(emailProf)); !errors.Is(err, auth.ErrEmailJaCadastrado) {
		t.Fatalf("err = %v, want ErrEmailJaCadastrado", err)
	}
}

func assertUserCount(t *testing.T, e *env, want int) {
	t.Helper()
	var n int
	if err := e.db.QueryRow(context.Background(), `SELECT count(*) FROM usuarios`).Scan(&n); err != nil {
		t.Fatalf("count: %v", err)
	}
	if n != want {
		t.Fatalf("usuarios = %d, want %d", n, want)
	}
}

// Revisão de segurança A1: o limite vale mesmo com tentativas simultâneas.
func TestLimiteDeTentativasConcorrente(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	const n = 40
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = e.svc.Entrar(context.Background(), userProf, "senha-errada-1234", ipTeste)
		}()
	}
	wg.Wait()
	cred, bloq := 0, 0
	for _, err := range errs {
		switch {
		case errors.Is(err, auth.ErrCredenciais):
			cred++
		case errors.Is(err, auth.ErrMuitasTentativas):
			bloq++
		default:
			t.Errorf("unexpected err: %v", err)
		}
	}
	if cred > 5 || cred+bloq != n {
		t.Fatalf("%d senhas testadas (máximo 5), %d bloqueadas", cred, bloq)
	}
}

// Revisão de segurança B1: nome gigante não vira chave gigante.
func TestLoginComUsuarioGigante(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	if _, err := e.svc.Entrar(ctx, strings.Repeat("x", 5000), "senha-errada-1234", ipTeste); !errors.Is(err, auth.ErrCredenciais) {
		t.Fatalf("err = %v", err)
	}
	var maxLen int
	if err := e.db.QueryRow(ctx, `SELECT max(length(chave)) FROM tentativas_login`).Scan(&maxLen); err != nil {
		t.Fatalf("select: %v", err)
	}
	if maxLen > 80 {
		t.Fatalf("chave com %d caracteres", maxLen)
	}
}
