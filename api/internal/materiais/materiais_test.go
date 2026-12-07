package materiais_test

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"regexp"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/armazenamento"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/cadastros"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/materiais"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

const (
	maxBytesTeste = 1024
	validadeTeste = 3 * time.Minute
)

// fixture: dados fictícios. prof leciona Matemática na turma A; a turma B tem outro aluno.
type fixture struct {
	svc                  *materiais.Service
	arm                  *armazenamento.Memoria
	db                   *pgxpool.Pool
	prof                 int64
	turmaA, turmaB, mat  int64
	alunoA1, alunoA2, b1 int64
}

func novaFixture(t *testing.T) *fixture {
	t.Helper()
	db := testdb.Fresh(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	f := &fixture{db: db, arm: armazenamento.NewMemoria()}
	f.svc = materiais.New(db, f.arm, materiais.Config{MaxBytes: maxBytesTeste, ValidadeLink: validadeTeste})
	q := func(sql string, args ...any) int64 {
		t.Helper()
		var id int64
		if err := db.QueryRow(ctx, sql, args...).Scan(&id); err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		return id
	}
	f.prof = q(`INSERT INTO usuarios (usuario, email, senha_hash, email_confirmado_em)
	            VALUES ('prof.ficticio', 'prof.ficticio@example.com', 'x', now()) RETURNING id`)
	f.turmaA = q(`INSERT INTO turmas (nome) VALUES ('Turma A') RETURNING id`)
	f.turmaB = q(`INSERT INTO turmas (nome) VALUES ('Turma B') RETURNING id`)
	f.mat = q(`INSERT INTO disciplinas (nome) VALUES ('Matemática') RETURNING id`)
	q(`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3) RETURNING id`, f.prof, f.turmaA, f.mat)
	aluno := func(turma int64, ident string) int64 {
		return q(`INSERT INTO alunos (turma_id, nome, identificador) VALUES ($1, 'Aluno Fictício '||$2, $2) RETURNING id`, turma, ident)
	}
	f.alunoA1, f.alunoA2, f.b1 = aluno(f.turmaA, "01"), aluno(f.turmaA, "02"), aluno(f.turmaB, "01")
	return f
}

func (f *fixture) novo(turma int64, nome string, conteudo []byte) materiais.NovoMaterial {
	return materiais.NovoMaterial{
		TurmaID: turma, DisciplinaID: f.mat, EnviadoPor: f.prof,
		Titulo: "Lista de frações", NomeArquivo: nome,
		Tamanho: int64(len(conteudo)), Conteudo: bytes.NewReader(conteudo),
	}
}

func (f *fixture) contar(t *testing.T, tabela string) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(context.Background(), `SELECT count(*) FROM `+tabela).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

var chaveRe = regexp.MustCompile(`^materiais/[0-9a-f]{32}$`)

// Critério: upload guardado no armazenamento S3, com chave aleatória.
func TestCriarGuardaNoArmazenamento(t *testing.T) {
	f := novaFixture(t)
	conteudo := append(append([]byte{}, inicioPDF...), []byte("resto do pdf")...)
	m, err := f.svc.Criar(context.Background(), f.novo(f.turmaA, "Frações 1.pdf", conteudo))
	if err != nil {
		t.Fatalf("Criar: %v", err)
	}
	if m.ID == 0 || m.Titulo != "Lista de frações" || m.NomeArquivo != "Frações 1.pdf" ||
		m.Tipo != "application/pdf" || m.Tamanho != int64(len(conteudo)) || m.TotalAlunos != 2 || m.Entregues != 0 {
		t.Errorf("material = %+v", m)
	}
	objs := f.arm.Objetos()
	if len(objs) != 1 {
		t.Fatalf("objetos no armazenamento = %d, want 1", len(objs))
	}
	var chave string
	if err := f.db.QueryRow(context.Background(), `SELECT chave_objeto FROM materiais WHERE id = $1`, m.ID).Scan(&chave); err != nil {
		t.Fatal(err)
	}
	if !chaveRe.MatchString(chave) {
		t.Errorf("chave %q não é aleatória no formato materiais/<hex>", chave)
	}
	obj, ok := objs[chave]
	if !ok || !bytes.Equal(obj.Dados, conteudo) || obj.Tipo != "application/pdf" {
		t.Errorf("objeto guardado = %+v", obj)
	}
}

// Critério: limite de tamanho. Nada vai ao armazenamento nem ao banco.
func TestCriarGrandeDemaisNaoGrava(t *testing.T) {
	f := novaFixture(t)
	grande := append(append([]byte{}, inicioPDF...), bytes.Repeat([]byte("x"), maxBytesTeste)...)
	_, err := f.svc.Criar(context.Background(), f.novo(f.turmaA, "grande.pdf", grande))
	if !errors.Is(err, materiais.ErrGrandeDemais) {
		t.Fatalf("err = %v, want ErrGrandeDemais", err)
	}
	// Tamanho declarado maior que o conteúdo: recusado.
	n := f.novo(f.turmaA, "mentiroso.pdf", inicioPDF)
	n.Tamanho = int64(len(inicioPDF)) + 100
	if _, err := f.svc.Criar(context.Background(), n); err == nil {
		t.Error("tamanho declarado diferente do conteúdo foi aceito")
	}
	if len(f.arm.Objetos()) != 0 || f.contar(t, "materiais") != 0 {
		t.Error("arquivo grande demais deixou rastro")
	}
}

// Critério: limite de tipo. Nada vai ao armazenamento nem ao banco.
func TestCriarTipoProibidoNaoGrava(t *testing.T) {
	f := novaFixture(t)
	for nome, conteudo := range map[string][]byte{"virus.exe": inicioEXE, "falso.pdf": inicioHTML, "zip.docx": inicioZIP} {
		if _, err := f.svc.Criar(context.Background(), f.novo(f.turmaA, nome, conteudo)); !errors.Is(err, materiais.ErrTipoNaoPermitido) {
			t.Errorf("%s: err = %v, want ErrTipoNaoPermitido", nome, err)
		}
	}
	if len(f.arm.Objetos()) != 0 || f.contar(t, "materiais") != 0 {
		t.Error("tipo proibido deixou rastro")
	}
}

func TestCriarDadosInvalidos(t *testing.T) {
	f := novaFixture(t)
	n := f.novo(f.turmaA, "aula.pdf", inicioPDF)
	n.Titulo = "  "
	if _, err := f.svc.Criar(context.Background(), n); !errors.Is(err, materiais.ErrDadosInvalidos) {
		t.Errorf("título vazio: err = %v", err)
	}
	if len(f.arm.Objetos()) != 0 {
		t.Error("dado inválido foi ao armazenamento")
	}
}

// Se o banco recusa, o objeto já enviado é removido; se o armazenamento falha, nada vai ao banco.
func TestCriarSemObjetoOrfaoNemLinhaSemArquivo(t *testing.T) {
	f := novaFixture(t)
	if _, err := f.svc.Criar(context.Background(), f.novo(999999, "aula.pdf", inicioPDF)); err == nil {
		t.Fatal("turma inexistente foi aceita")
	}
	if len(f.arm.Objetos()) != 0 {
		t.Error("objeto órfão ficou no armazenamento")
	}
	f.arm.FalharEnvio(errors.New("s3 fora do ar"))
	if _, err := f.svc.Criar(context.Background(), f.novo(f.turmaA, "aula.pdf", inicioPDF)); err == nil {
		t.Fatal("falha do armazenamento foi ignorada")
	}
	if f.contar(t, "materiais") != 0 {
		t.Error("linha gravada sem arquivo")
	}
}

// Critério: listagem respeita turma + disciplina, com o acompanhamento de entrega.
func TestListarEContadoresDeEntrega(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	mA, err := f.svc.Criar(ctx, f.novo(f.turmaA, "a.pdf", inicioPDF))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Criar(ctx, f.novo(f.turmaB, "b.pdf", inicioPDF)); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.MarcarEntrega(ctx, mA.ID, f.alunoA1); err != nil {
		t.Fatalf("MarcarEntrega: %v", err)
	}
	// Marcar de novo não muda nada.
	if err := f.svc.MarcarEntrega(ctx, mA.ID, f.alunoA1); err != nil {
		t.Fatalf("MarcarEntrega repetida: %v", err)
	}
	lista, err := f.svc.Listar(ctx, f.turmaA, f.mat)
	if err != nil {
		t.Fatal(err)
	}
	if len(lista) != 1 || lista[0].ID != mA.ID || lista[0].Entregues != 1 || lista[0].TotalAlunos != 2 {
		t.Fatalf("lista da turma A = %+v", lista)
	}
	entregas, err := f.svc.ListarEntregas(ctx, mA.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(entregas) != 2 {
		t.Fatalf("entregas = %+v, want os 2 alunos da turma A", entregas)
	}
	for _, e := range entregas {
		if e.AlunoID == f.b1 {
			t.Error("aluno de outra turma na lista de entregas")
		}
		if (e.AlunoID == f.alunoA1) != (e.EntregueEm != nil) {
			t.Errorf("entrega de %d = %v", e.AlunoID, e.EntregueEm)
		}
	}
	if err := f.svc.DesmarcarEntrega(ctx, mA.ID, f.alunoA1); err != nil {
		t.Fatal(err)
	}
	if lista, _ = f.svc.Listar(ctx, f.turmaA, f.mat); lista[0].Entregues != 0 {
		t.Errorf("depois de desmarcar: %+v", lista[0])
	}
}

// Critério: entrega respeita o vínculo: aluno de outra turma não entra.
func TestEntregaDeAlunoDeOutraTurma(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	m, err := f.svc.Criar(ctx, f.novo(f.turmaA, "a.pdf", inicioPDF))
	if err != nil {
		t.Fatal(err)
	}
	for _, aluno := range []int64{f.b1, 999999} {
		if err := f.svc.MarcarEntrega(ctx, m.ID, aluno); !errors.Is(err, materiais.ErrAlunoNaoEncontrado) {
			t.Errorf("marcar aluno %d: err = %v, want ErrAlunoNaoEncontrado", aluno, err)
		}
		if err := f.svc.DesmarcarEntrega(ctx, m.ID, aluno); !errors.Is(err, materiais.ErrAlunoNaoEncontrado) {
			t.Errorf("desmarcar aluno %d: err = %v, want ErrAlunoNaoEncontrado", aluno, err)
		}
	}
	if f.contar(t, "material_entregas") != 0 {
		t.Error("entrega gravada para aluno de outra turma")
	}
	// O banco também recusa, por qualquer caminho.
	if _, err := f.db.Exec(ctx, `INSERT INTO material_entregas (material_id, aluno_id, turma_id) VALUES ($1, $2, $3)`,
		m.ID, f.b1, f.turmaA); err == nil {
		t.Error("o banco aceitou entrega de aluno de outra turma")
	}
}

func TestRemoverAlunoApagaEntregasETurmaComMaterialFicaEmUso(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	m, err := f.svc.Criar(ctx, f.novo(f.turmaA, "a.pdf", inicioPDF))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.svc.MarcarEntrega(ctx, m.ID, f.alunoA1); err != nil {
		t.Fatal(err)
	}
	cad := cadastros.NewStore(f.db)
	if err := cad.RemoverAluno(ctx, f.turmaA, f.alunoA1); err != nil {
		t.Fatalf("remover aluno com entrega: %v", err)
	}
	if f.contar(t, "material_entregas") != 0 {
		t.Error("entrega do aluno removido ficou")
	}
	// Sem vínculo e sem alunos, a turma ainda tem material: recusado.
	if _, err := f.db.Exec(ctx, `DELETE FROM alunos WHERE turma_id = $1`, f.turmaA); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `DELETE FROM vinculos`); err != nil {
		t.Fatal(err)
	}
	if err := cad.RemoverTurma(ctx, f.turmaA); !errors.Is(err, cadastros.ErrEmUso) {
		t.Errorf("remover turma com material: err = %v, want ErrEmUso", err)
	}
	if err := cad.RemoverDisciplina(ctx, f.mat); !errors.Is(err, cadastros.ErrEmUso) {
		t.Errorf("remover disciplina com material: err = %v, want ErrEmUso", err)
	}
}

// Critério: o link assinado expira (validade configurada) e baixa como anexo com o nome original.
func TestLinkDownload(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	m, err := f.svc.Criar(ctx, f.novo(f.turmaA, "Frações 1.pdf", inicioPDF))
	if err != nil {
		t.Fatal(err)
	}
	antes := time.Now()
	link, err := f.svc.LinkDownload(ctx, m.ID)
	if err != nil {
		t.Fatalf("LinkDownload: %v", err)
	}
	pedidos := f.arm.Links()
	if len(pedidos) != 1 {
		t.Fatalf("links pedidos ao armazenamento = %d", len(pedidos))
	}
	p := pedidos[0]
	if p.Validade != validadeTeste || p.NomeArquivo != "Frações 1.pdf" || p.Tipo != "application/pdf" || !chaveRe.MatchString(p.Chave) {
		t.Errorf("pedido de link = %+v", p)
	}
	if link.URL == "" || link.ExpiraEm.Before(antes.Add(validadeTeste)) || link.ExpiraEm.After(time.Now().Add(validadeTeste)) {
		t.Errorf("link = %+v", link)
	}
	if _, err := f.svc.LinkDownload(ctx, 999999); !errors.Is(err, materiais.ErrNaoEncontrado) {
		t.Errorf("material inexistente: err = %v", err)
	}
}

// O alvo (turma + disciplina) que a política usa vem do banco, nunca do cliente.
func TestAlvo(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	m, err := f.svc.Criar(ctx, f.novo(f.turmaA, "a.pdf", inicioPDF))
	if err != nil {
		t.Fatal(err)
	}
	turma, disciplina, err := f.svc.Alvo(ctx, m.ID)
	if err != nil || turma != f.turmaA || disciplina != f.mat {
		t.Errorf("Alvo = %d, %d, %v", turma, disciplina, err)
	}
	if _, _, err := f.svc.Alvo(ctx, 999999); !errors.Is(err, materiais.ErrNaoEncontrado) {
		t.Errorf("inexistente: err = %v", err)
	}
}
