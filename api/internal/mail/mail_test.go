package mail_test

import (
	"bufio"
	"context"
	"net"
	"strings"
	"sync"
	"testing"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/mail"
)

// fakeSMTP is a minimal SMTP server that records one message, enough to check what
// the API sends to Mailpit in development.
type fakeSMTP struct {
	addr string
	mu   sync.Mutex
	rcpt []string
	data string
	done chan struct{}
}

func startFakeSMTP(t *testing.T) *fakeSMTP {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	f := &fakeSMTP{addr: ln.Addr().String(), done: make(chan struct{})}
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		defer close(f.done)
		r := bufio.NewReader(conn)
		write := func(s string) { _, _ = conn.Write([]byte(s + "\r\n")) }
		write("220 fake ESMTP")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				write("250 fake")
			case strings.HasPrefix(cmd, "MAIL FROM"):
				write("250 ok")
			case strings.HasPrefix(cmd, "RCPT TO"):
				f.mu.Lock()
				f.rcpt = append(f.rcpt, strings.TrimSpace(line))
				f.mu.Unlock()
				write("250 ok")
			case cmd == "DATA":
				write("354 go")
				var b strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if l == ".\r\n" {
						break
					}
					b.WriteString(l)
				}
				f.mu.Lock()
				f.data = b.String()
				f.mu.Unlock()
				write("250 queued")
			case cmd == "QUIT":
				write("221 bye")
				return
			default:
				write("502 no")
			}
		}
	}()
	return f
}

func TestSMTPSendsMessage(t *testing.T) {
	srv := startFakeSMTP(t)
	m := mail.SMTP{Addr: srv.addr, From: "nao-responda@rubrica.local", AllowPlaintext: true}
	msg := mail.Message{
		To:      "prof.ficticio@example.com",
		Subject: "Confirmação de e-mail",
		Body:    "Abra http://localhost:3000/confirmar-email#token=abc123",
	}
	if err := m.Send(context.Background(), msg); err != nil {
		t.Fatalf("Send: %v", err)
	}
	<-srv.done

	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.rcpt) != 1 || !strings.Contains(srv.rcpt[0], "prof.ficticio@example.com") {
		t.Errorf("rcpt = %v", srv.rcpt)
	}
	for _, want := range []string{
		"To: prof.ficticio@example.com",
		"From: nao-responda@rubrica.local",
		"Content-Type: text/plain; charset=utf-8",
		"#token=abc123",
	} {
		if !strings.Contains(srv.data, want) {
			t.Errorf("message should contain %q, got:\n%s", want, srv.data)
		}
	}
}

func TestSMTPRejectsHeaderInjection(t *testing.T) {
	m := mail.SMTP{Addr: "127.0.0.1:1", From: "nao-responda@rubrica.local"}
	for _, msg := range []mail.Message{
		{To: "a@example.com\r\nBcc: b@example.com", Subject: "x", Body: "y"},
		{To: "a@example.com", Subject: "x\r\nBcc: b@example.com", Body: "y"},
	} {
		if err := m.Send(context.Background(), msg); err == nil {
			t.Errorf("Send(%q) should fail", msg.To+"|"+msg.Subject)
		}
	}
}

func TestRecorderKeepsMessages(t *testing.T) {
	var r mail.Recorder
	_ = r.Send(context.Background(), mail.Message{To: "a@example.com", Subject: "s", Body: "b"})
	got := r.Messages()
	if len(got) != 1 || got[0].To != "a@example.com" {
		t.Fatalf("Messages = %+v", got)
	}
}

// Revisão de segurança M3: fora do dev, sem STARTTLS o token não sai em claro.
func TestSMTPExigeTLSPorPadrao(t *testing.T) {
	srv := startFakeSMTP(t)
	m := mail.SMTP{Addr: srv.addr, From: "nao-responda@rubrica.local"}
	err := m.Send(context.Background(), mail.Message{To: "prof.ficticio@example.com", Subject: "s", Body: "#token=segredo"})
	if err == nil {
		t.Fatal("Send deveria falhar sem STARTTLS")
	}
	<-srv.done
	srv.mu.Lock()
	defer srv.mu.Unlock()
	if len(srv.rcpt) != 0 || srv.data != "" {
		t.Fatalf("nada deveria ter sido enviado: rcpt=%v", srv.rcpt)
	}
}
