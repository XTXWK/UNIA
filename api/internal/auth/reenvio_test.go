package auth_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"net/textproto"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/auth"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
)

// Valores de newEnv para o reenvio.
const (
	reenvioJanela   = time.Hour
	reenvioPorConta = 3
	reenvioPorIP    = 20
)

// registerUnconfirmed runs invite → cadastro and returns the first confirmation token.
func (e *env) registerUnconfirmed(t *testing.T) string {
	t.Helper()
	conv := e.invite(t, emailProf)
	if err := e.svc.Cadastrar(context.Background(), auth.Cadastro{Convite: conv, Usuario: userProf, Senha: senhaProf}); err != nil {
		t.Fatalf("Cadastrar: %v", err)
	}
	return e.lastToken(t, emailProf)
}

// reenviar asks for a new link and waits for the asynchronous e-mail.
func (e *env) reenviar(t *testing.T, email, ip string) error {
	t.Helper()
	err := e.svc.ReenviarConfirmacao(context.Background(), email, ip)
	e.esperarEnvios(t)
	return err
}

func (e *env) esperarEnvios(t *testing.T) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := e.svc.EsperarEnvios(ctx); err != nil {
		t.Fatalf("EsperarEnvios: %v", err)
	}
}

func (e *env) mailsTo(to string) int {
	n := 0
	for _, m := range e.mail.Messages() {
		if m.To == to {
			n++
		}
	}
	return n
}

// Critério: resposta sempre a mesma, exista a conta ou não, confirmada ou não.
func TestReenvioRespostaIgualParaQualquerConta(t *testing.T) {
	e := newEnv(t)
	e.registerUnconfirmed(t)
	antes := len(e.mail.Messages())

	casos := []string{
		emailProf,                      // existe, não confirmada
		"  PROF.Ficticio@Example.com ", // mesma conta, outra grafia
		"nao.existe@example.com",       // não existe
		"invalido",                     // malformado
		"",                             // vazio
		strings.Repeat("a", 300) + "@example.com",
	}
	for _, email := range casos {
		if err := e.reenviar(t, email, ipTeste); err != nil {
			t.Errorf("email %q: err = %v, want nil", email, err)
		}
	}
	// Só a conta não confirmada recebe, e só ela (até o limite por conta).
	for _, m := range e.mail.Messages()[antes:] {
		if m.To != emailProf {
			t.Errorf("e-mail para %q: só a conta não confirmada deveria receber", m.To)
		}
	}
	if got := len(e.mail.Messages()) - antes; got != 2 {
		t.Errorf("e-mails enviados = %d, want 2 (limite de %d por conta, contando o do cadastro)", got, reenvioPorConta)
	}
}

// Critério: conta já confirmada não recebe e-mail novo.
func TestReenvioContaConfirmadaNaoRecebe(t *testing.T) {
	e := newEnv(t)
	e.registerConfirmed(t)
	antes := e.mailsTo(emailProf)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if got := e.mailsTo(emailProf); got != antes {
		t.Fatalf("conta confirmada recebeu %d e-mail(s) novo(s)", got-antes)
	}
	var n int
	if err := e.db.QueryRow(context.Background(), `SELECT count(*) FROM confirmacoes_email`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("confirmações no banco = %d, want 1 (nenhum token novo)", n)
	}
}

// Critério: o novo link invalida o anterior e é de uso único.
func TestReenvioInvalidaAnteriorEUsoUnico(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	primeiro := e.registerUnconfirmed(t)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	novo := e.lastToken(t, emailProf)
	if novo == primeiro {
		t.Fatal("o reenvio repetiu o token")
	}
	if err := e.svc.ConfirmarEmail(ctx, primeiro); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("link anterior: err = %v, want ErrTokenInvalido", err)
	}
	if err := e.svc.ConfirmarEmail(ctx, novo); err != nil {
		t.Fatalf("link novo: %v", err)
	}
	if err := e.svc.ConfirmarEmail(ctx, novo); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("link novo reusado: err = %v, want ErrTokenInvalido", err)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); err != nil {
		t.Fatalf("login depois de confirmar pelo reenvio: %v", err)
	}
}

// Critério: o novo link tem validade; o caso de uso é o link de 24 h vencido.
func TestReenvioDepoisDeVencerETemValidade(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerUnconfirmed(t)
	e.clock.Advance(24*time.Hour + time.Second)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	novo := e.lastToken(t, emailProf)
	if !strings.Contains(e.mail.Messages()[len(e.mail.Messages())-1].Body, "24 horas") {
		t.Error("o e-mail deveria dizer a validade do link")
	}
	e.clock.Advance(24*time.Hour + time.Second)
	if err := e.svc.ConfirmarEmail(ctx, novo); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("link novo vencido: err = %v, want ErrTokenInvalido", err)
	}
}

// Critério: o banco guarda só o hash do novo token.
func TestReenvioGuardaSoHash(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerUnconfirmed(t)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	novo := e.lastToken(t, emailProf)
	sum := sha256.Sum256([]byte(novo))
	var dump string
	var temHash bool
	err := e.db.QueryRow(ctx, `SELECT
		coalesce(string_agg(encode(token_hash,'escape') || encode(token_hash,'hex') || encode(token_hash,'base64'), ','), ''),
		bool_or(token_hash = $1)
		FROM confirmacoes_email`, sum[:]).Scan(&dump, &temHash)
	if err != nil {
		t.Fatalf("select: %v", err)
	}
	if strings.Contains(dump, novo) {
		t.Fatal("token em claro no banco")
	}
	if !temHash {
		t.Fatal("o banco deveria guardar o SHA-256 do token novo")
	}
}

// Critério: limite por conta, sem permitir bloquear o dono. Passado o limite,
// nada é enviado (a resposta não muda) e o último link enviado continua valendo:
// quem pede em nome de outra pessoa só faz o link chegar à caixa dela.
func TestReenvioLimitePorContaNaoBloqueiaODono(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerUnconfirmed(t) // 1º e-mail de confirmação da janela
	for i := range reenvioPorConta - 1 {
		if err := e.reenviar(t, emailProf, fmt.Sprintf("198.51.100.%d", i+1)); err != nil {
			t.Fatalf("reenvio %d: %v", i+1, err)
		}
	}
	ultimo := e.lastToken(t, emailProf)
	antes := e.mailsTo(emailProf)
	for i := range 5 {
		if err := e.reenviar(t, emailProf, fmt.Sprintf("198.51.100.%d", 50+i)); err != nil {
			t.Fatalf("acima do limite: err = %v, want nil (resposta igual)", err)
		}
	}
	if got := e.mailsTo(emailProf); got != antes {
		t.Fatalf("acima do limite foram enviados %d e-mail(s)", got-antes)
	}
	if err := e.svc.ConfirmarEmail(ctx, ultimo); err != nil {
		t.Fatalf("o último link enviado deveria continuar valendo: %v", err)
	}
}

func TestReenvioLimitePorContaReabreDepoisDaJanela(t *testing.T) {
	e := newEnv(t)
	e.registerUnconfirmed(t)
	for range reenvioPorConta + 2 {
		if err := e.reenviar(t, emailProf, ipTeste); err != nil {
			t.Fatalf("reenviar: %v", err)
		}
	}
	antes := e.mailsTo(emailProf)
	e.clock.Advance(reenvioJanela + time.Second)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	if got := e.mailsTo(emailProf); got != antes+1 {
		t.Fatalf("depois da janela: %d e-mail(s) novo(s), want 1", got-antes)
	}
}

// Critério: limite por IP, igual exista a conta ou não.
func TestReenvioLimitePorIP(t *testing.T) {
	e := newEnv(t)
	for i := range reenvioPorIP {
		if err := e.reenviar(t, fmt.Sprintf("ficticio%d@example.com", i), ipTeste); err != nil {
			t.Fatalf("pedido %d: %v", i+1, err)
		}
	}
	if err := e.reenviar(t, "outro@example.com", ipTeste); !errors.Is(err, auth.ErrMuitasTentativas) {
		t.Fatalf("acima do limite por IP: err = %v, want ErrMuitasTentativas", err)
	}
	if err := e.reenviar(t, "outro@example.com", "198.51.100.9"); err != nil {
		t.Fatalf("outro IP não deveria estar bloqueado: %v", err)
	}
	e.clock.Advance(reenvioJanela + time.Second)
	if err := e.reenviar(t, "outro@example.com", ipTeste); err != nil {
		t.Fatalf("depois da janela: %v", err)
	}
}

// O limite do reenvio não mexe no do login, e vice-versa.
func TestReenvioNaoConsomeLimiteDoLogin(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerConfirmed(t)
	for range reenvioPorIP {
		_ = e.reenviar(t, emailProf, ipTeste)
	}
	if _, err := e.svc.Entrar(ctx, userProf, senhaProf, ipTeste); err != nil {
		t.Fatalf("login depois de reenvios do mesmo IP: %v", err)
	}
}

// Pedidos simultâneos deixam um único link pendente válido.
func TestReenvioConcorrenteDeixaUmLinkValido(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerUnconfirmed(t)
	e.clock.Advance(reenvioJanela + time.Second) // zera a janela por conta
	var wg sync.WaitGroup
	for i := range reenvioPorConta {
		wg.Go(func() {
			if err := e.svc.ReenviarConfirmacao(ctx, emailProf, fmt.Sprintf("198.51.100.%d", i+1)); err != nil {
				t.Errorf("reenviar: %v", err)
			}
		})
	}
	wg.Wait()
	e.esperarEnvios(t)
	var validos int
	if err := e.db.QueryRow(ctx,
		`SELECT count(*) FROM confirmacoes_email WHERE usado_em IS NULL AND expira_em > $1`,
		e.clock.Now()).Scan(&validos); err != nil {
		t.Fatal(err)
	}
	if validos != 1 {
		t.Fatalf("links pendentes válidos = %d, want 1", validos)
	}
	// Os e-mails saem em segundo plano e podem chegar fora de ordem: exatamente um
	// dos links enviados confirma.
	confirmou := 0
	for _, m := range e.mail.Messages() {
		tok := tokenRe.FindStringSubmatch(m.Body)
		if m.To != emailProf || tok == nil {
			continue
		}
		if e.svc.ConfirmarEmail(ctx, tok[1]) == nil {
			confirmou++
		}
	}
	if confirmou != 1 {
		t.Fatalf("links que confirmaram = %d, want 1", confirmou)
	}
}

// Revisão de segurança (M1): conta inexistente e conta confirmada não podem ser
// distinguidas pelo tempo. SELECT ... FOR UPDATE gravaria a trava na linha (xmax)
// e faria o commit esperar o WAL só quando a conta existe.
func TestReenvioContaConfirmadaNaoTravaALinha(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	e.registerConfirmed(t)
	var antes, depois string
	if err := e.db.QueryRow(ctx, `SELECT xmax::text FROM usuarios WHERE email = $1`, emailProf).Scan(&antes); err != nil {
		t.Fatal(err)
	}
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	if err := e.db.QueryRow(ctx, `SELECT xmax::text FROM usuarios WHERE email = $1`, emailProf).Scan(&depois); err != nil {
		t.Fatal(err)
	}
	if antes != depois {
		t.Fatalf("o reenvio gravou trava na linha da conta confirmada (xmax %s → %s)", antes, depois)
	}
}

// Revisão de segurança (M2): teto diário por conta, mesmo de IPs diferentes e
// respeitando o limite por hora.
func TestReenvioLimiteDiarioPorConta(t *testing.T) {
	e := newEnv(t)
	e.registerUnconfirmed(t) // 1º e-mail do dia
	inicio := e.mailsTo(emailProf)
	for h := range 24 {
		if err := e.reenviar(t, emailProf, fmt.Sprintf("198.51.100.%d", h+1)); err != nil {
			t.Fatalf("hora %d: %v", h, err)
		}
		e.clock.Advance(59 * time.Minute)
	}
	// Até 6 e-mails de confirmação em 24 h, contando o do cadastro.
	if got := e.mailsTo(emailProf) - inicio; got != 5 {
		t.Fatalf("reenvios em 24 h = %d, want 5 (teto diário de 6 com o do cadastro)", got)
	}
}

// Revisão de segurança (S1): a invalidação não depende do relógio de uma
// confirmação concorrente que começou antes do reenvio.
func TestReenvioInvalidaMesmoComRelogioAnterior(t *testing.T) {
	e := newEnv(t)
	primeiro := e.registerUnconfirmed(t)
	e.clock.Advance(time.Minute)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	e.clock.Advance(-2 * time.Minute) // relógio anterior até ao criado_em do primeiro link
	if err := e.svc.ConfirmarEmail(context.Background(), primeiro); !errors.Is(err, auth.ErrTokenInvalido) {
		t.Fatalf("link anterior: err = %v, want ErrTokenInvalido", err)
	}
}

type mailerFunc func(context.Context, mail.Message) error

func (f mailerFunc) Send(ctx context.Context, m mail.Message) error { return f(ctx, m) }

// newEnvComMailer is newEnv whose resend e-mails go through m.
func newEnvComMailer(t *testing.T, m mail.Mailer) (*env, *bytes.Buffer) {
	t.Helper()
	e := newEnv(t)
	var logs bytes.Buffer
	e.svc = auth.New(e.db, m, auth.Config{
		WebBaseURL: "http://localhost:3000",
		Logger:     slog.New(slog.NewJSONHandler(&logs, nil)),
		Now:        e.clock.Now,
	})
	return e, &logs
}

func insertUnconfirmed(t *testing.T, e *env) {
	t.Helper()
	if _, err := e.db.Exec(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash) VALUES ($1, $2, 'x')`, userProf, emailProf); err != nil {
		t.Fatalf("insert: %v", err)
	}
}

// Revisão de segurança (M3): pânico no envio em segundo plano não derruba a API
// e não vai para o log com o conteúdo.
func TestReenvioPanicoNoEnvioNaoDerrubaAAPI(t *testing.T) {
	e, logs := newEnvComMailer(t, mailerFunc(func(_ context.Context, m mail.Message) error {
		panic("falha fictícia: " + m.To + " " + m.Body)
	}))
	insertUnconfirmed(t, e)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	out := logs.String()
	if !strings.Contains(out, "confirmation e-mail panic") {
		t.Fatalf("o pânico deveria ir para o log: %s", out)
	}
	for _, s := range []string{"#token=", "confirmar-email", emailProf} {
		if strings.Contains(out, s) {
			t.Errorf("%q apareceu no log", s)
		}
	}
}

// Revisão de segurança (S4): a resposta do servidor SMTP pode citar o
// destinatário em qualquer grafia; o log leva só etapa e código.
func TestReenvioFalhaSMTPNoLogSemDestinatario(t *testing.T) {
	e, logs := newEnvComMailer(t, mailerFunc(func(context.Context, mail.Message) error {
		return fmt.Errorf("mail: rcpt: %w", &textproto.Error{
			Code: 550, Msg: "5.1.1 <PROF.FICTICIO@EXAMPLE.COM>: Recipient address rejected",
		})
	}))
	insertUnconfirmed(t, e)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("reenviar: %v", err)
	}
	out := logs.String()
	if !strings.Contains(out, `"etapa":"rcpt"`) || !strings.Contains(out, `"smtp_code":550`) {
		t.Fatalf("log deveria trazer etapa e código: %s", out)
	}
	if strings.Contains(strings.ToLower(out), "prof.ficticio") || strings.Contains(out, "Recipient") {
		t.Errorf("texto do servidor SMTP no log: %s", out)
	}
}

// Revisão de segurança (M1, 2ª rodada): nenhum trabalho que depende da conta
// fica no caminho da resposta. Com a trava do reenvio presa por outra conexão, o
// pedido responde do mesmo jeito para conta pendente e para e-mail desconhecido;
// o trabalho da conta só termina depois que a trava é solta.
func TestReenvioRespondeSemEsperarTrabalhoDaConta(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	primeiro := e.registerUnconfirmed(t)
	conn, err := e.db.Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	for _, email := range []string{emailProf, "nao.existe@example.com"} {
		if _, err := conn.Exec(ctx, `SELECT pg_advisory_lock($1, hashtext($2))`, auth.ResendLockClass, email); err != nil {
			t.Fatal(err)
		}
	}
	antes := e.mailsTo(emailProf)
	for _, email := range []string{emailProf, "nao.existe@example.com"} {
		rctx, cancel := context.WithTimeout(ctx, 2*time.Second)
		err := e.svc.ReenviarConfirmacao(rctx, email, ipTeste)
		cancel()
		if err != nil {
			t.Fatalf("%s: a resposta esperou o trabalho da conta: %v", email, err)
		}
	}
	if err := e.svc.ConfirmarEmail(ctx, primeiro); err != nil {
		t.Fatalf("com a trava presa, nada da conta deveria ter mudado ainda: %v", err)
	}
	if _, err := conn.Exec(ctx, `SELECT pg_advisory_unlock_all()`); err != nil {
		t.Fatal(err)
	}
	// Solta a trava, o trabalho em segundo plano encontra a conta já confirmada
	// (pelo ConfirmarEmail acima) e não manda nada.
	e.esperarEnvios(t)
	if got := e.mailsTo(emailProf); got != antes {
		t.Fatalf("conta já confirmada recebeu %d e-mail(s) novo(s)", got-antes)
	}
}

// Revisão de segurança (3ª rodada): o trabalho em segundo plano tem teto; acima
// dele o pedido é descartado com a mesma resposta e log sem dados.
func TestReenvioTetoDeTrabalhoEmSegundoPlano(t *testing.T) {
	e := newEnv(t)
	solta := make(chan struct{})
	var logs bytes.Buffer
	var mu sync.Mutex
	enviados := 0
	e.svc = auth.New(e.db, mailerFunc(func(context.Context, mail.Message) error {
		<-solta
		mu.Lock()
		enviados++
		mu.Unlock()
		return nil
	}), auth.Config{
		WebBaseURL: "http://localhost:3000", MaxResendsInFlight: 2,
		Logger: slog.New(slog.NewJSONHandler(&logs, nil)), Now: e.clock.Now,
	})
	ctx := context.Background()
	for i := range 4 {
		email := fmt.Sprintf("ficticio%d@example.com", i)
		if _, err := e.db.Exec(ctx, `INSERT INTO usuarios (usuario, email, senha_hash) VALUES ($1, $2, 'x')`,
			fmt.Sprintf("ficticio%d", i), email); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.ReenviarConfirmacao(ctx, email, ipTeste); err != nil {
			t.Fatalf("pedido %d: err = %v, want nil", i, err)
		}
	}
	close(solta)
	e.esperarEnvios(t)
	if enviados != 2 {
		t.Fatalf("enviados = %d, want 2 (teto de 2 em segundo plano)", enviados)
	}
	out := logs.String()
	if strings.Count(out, "confirmation resend dropped") != 2 {
		t.Fatalf("descartes no log: %s", out)
	}
	if strings.Contains(out, "@example.com") {
		t.Errorf("e-mail no log: %s", out)
	}
	// Depois de soltar, há vaga de novo.
	if err := e.reenviar(t, "ficticio2@example.com", ipTeste); err != nil {
		t.Fatal(err)
	}
	if enviados != 3 {
		t.Fatalf("depois de liberar as vagas: enviados = %d, want 3", enviados)
	}
}

// Encerrar recusa trabalho novo (sem Add concorrente com Wait) e a resposta não muda.
func TestReenvioEncerrarRecusaTrabalhoNovo(t *testing.T) {
	e := newEnv(t)
	ctx := context.Background()
	primeiro := e.registerUnconfirmed(t)
	if err := e.svc.Encerrar(ctx); err != nil {
		t.Fatal(err)
	}
	antes := e.mailsTo(emailProf)
	if err := e.reenviar(t, emailProf, ipTeste); err != nil {
		t.Fatalf("err = %v, want nil", err)
	}
	if e.mailsTo(emailProf) != antes {
		t.Fatal("encerrado, o serviço não deveria mandar e-mail")
	}
	if err := e.svc.ConfirmarEmail(ctx, primeiro); err != nil {
		t.Fatalf("encerrado, o link anterior não deveria ter sido invalidado: %v", err)
	}
}
