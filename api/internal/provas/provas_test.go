package provas_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/provas"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

// cfgTeste são tetos pequenos, para os testes de limite caberem em poucas questões.
// O limite de rascunhos por hora fica alto: só os testes do limite o apertam.
var cfgTeste = provas.Config{MaxQuestoes: 10, MaxAlternativas: 5, MaxPontos: 10, MaxRascunhosPorHora: 1000}

// fixture: dados fictícios. prof leciona Matemática na turma A; a turma B tem um
// material de Matemática de outro professor; a turma A tem um material de História.
type fixture struct {
	svc                      *provas.Service
	db                       *pgxpool.Pool
	prof                     int64
	turmaA, turmaB, mat      int64
	matA, matB, matHistoriaA int64
}

func novaFixture(t *testing.T) *fixture {
	t.Helper()
	db := testdb.Fresh(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, db, slog.New(slog.NewTextHandler(io.Discard, nil))); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	f := &fixture{db: db, svc: provas.New(db, cfgTeste)}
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
	hist := q(`INSERT INTO disciplinas (nome) VALUES ('História') RETURNING id`)
	q(`INSERT INTO vinculos (professor_id, turma_id, disciplina_id) VALUES ($1, $2, $3) RETURNING id`, f.prof, f.turmaA, f.mat)
	material := func(turma, disciplina int64, chave string) int64 {
		return q(`INSERT INTO materiais (turma_id, disciplina_id, enviado_por, titulo, nome_arquivo, tipo, tamanho, chave_objeto)
		          VALUES ($1, $2, $3, 'Lista fictícia', 'lista.pdf', 'application/pdf', 10, $4) RETURNING id`,
			turma, disciplina, f.prof, chave)
	}
	f.matA = material(f.turmaA, f.mat, "materiais/aaaa")
	f.matB = material(f.turmaB, f.mat, "materiais/bbbb")
	f.matHistoriaA = material(f.turmaA, hist, "materiais/cccc")
	return f
}

func paramsPadrao() provas.Parametros {
	return provas.Parametros{Questoes: []provas.GrupoQuestoes{
		{Tipo: provas.Objetiva, Quantidade: 3, Alternativas: 4, Pontos: 1},
		{Tipo: provas.Discursiva, Quantidade: 1, Pontos: 2.5},
	}}
}

func (f *fixture) nova(p provas.Parametros, materiais ...int64) provas.NovaProva {
	if materiais == nil {
		materiais = []int64{f.matA}
	}
	return provas.NovaProva{
		TurmaID: f.turmaA, DisciplinaID: f.mat, CriadoPor: f.prof,
		Tipo: provas.TipoProva, Titulo: "Prova bimestral fictícia", Materiais: materiais, Parametros: p,
	}
}

func (f *fixture) criar(t *testing.T) provas.Prova {
	t.Helper()
	p, err := f.svc.Criar(context.Background(), f.nova(paramsPadrao()))
	if err != nil {
		t.Fatalf("Criar: %v", err)
	}
	return p
}

func (f *fixture) contar(t *testing.T, tabela string) int {
	t.Helper()
	var n int
	if err := f.db.QueryRow(context.Background(), `SELECT count(*) FROM `+tabela).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// jobDaProva devolve o id do job draft_exam da prova.
func (f *fixture) jobDaProva(t *testing.T, provaID int64) int64 {
	t.Helper()
	var jid int64
	if err := f.db.QueryRow(context.Background(),
		`SELECT rascunho_job_id FROM provas WHERE id = $1`, provaID).Scan(&jid); err != nil {
		t.Fatal(err)
	}
	return jid
}

// simularWorker grava no job da prova o que o worker gravaria (formato de docs/spec/jobs.md).
func (f *fixture) simularWorker(t *testing.T, provaID int64, status, result string) {
	t.Helper()
	var r any
	if result != "" {
		r = result
	}
	if _, err := f.db.Exec(context.Background(),
		`UPDATE jobs SET status = $2, result = $3::jsonb, updated_at = now() WHERE id = $1`,
		f.jobDaProva(t, provaID), status, r); err != nil {
		t.Fatalf("simular worker: %v", err)
	}
}

const resultadoValido = `{
  "modelo": "modelo-ficticio/v1",
  "versao_prompt": "draft_exam/v1",
  "questoes": [
    {"tipo": "objetiva", "enunciado": "Quanto é 1/2 + 1/4?", "alternativas": ["1/4", "3/4", "2/6", "1"], "gabarito": 1, "pontos": 1},
    {"tipo": "discursiva", "enunciado": "Explique a soma de frações.", "criterio": "Cita denominador comum.", "pontos": 2.5}
  ]
}`

func (f *fixture) criarComResultado(t *testing.T) provas.Prova {
	t.Helper()
	p := f.criar(t)
	f.simularWorker(t, p.ID, "done", resultadoValido)
	got, err := f.svc.Obter(context.Background(), p.ID)
	if err != nil {
		t.Fatalf("Obter: %v", err)
	}
	return got
}

func gabarito(i int) *int { return &i }

func questoesEditadas() []provas.Questao {
	return []provas.Questao{
		{Tipo: provas.Objetiva, Enunciado: "Quanto é 1/3 + 1/3?", Alternativas: []string{"2/3", "2/6", "1"}, Gabarito: gabarito(0), Pontos: 2},
		{Tipo: provas.Discursiva, Enunciado: "Some 1/2 e 1/5.", Criterio: "Resultado 7/10.", Pontos: 3},
	}
}

// Critério: criar rascunho grava o job draft_exam na mesma transação.
func TestCriarGravaJobDraftExamNaMesmaTransacao(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()

	p := f.criar(t)
	if p.Status != provas.Rascunho || p.Geracao != provas.GeracaoPendente || len(p.Questoes) != 0 {
		t.Errorf("prova criada = %+v", p)
	}
	var tipo, status string
	var payload []byte
	if err := f.db.QueryRow(ctx, `SELECT tipo, status, payload FROM jobs WHERE id = $1`, f.jobDaProva(t, p.ID)).
		Scan(&tipo, &status, &payload); err != nil {
		t.Fatalf("job da prova: %v", err)
	}
	if tipo != provas.TipoJobDraftExam || status != "pending" {
		t.Errorf("job = %s/%s, want draft_exam/pending", tipo, status)
	}
	var pl provas.PayloadDraftExam
	if err := json.Unmarshal(payload, &pl); err != nil {
		t.Fatalf("payload: %v", err)
	}
	want := provas.PayloadDraftExam{
		Tipo:       provas.TipoProva,
		Materiais:  []provas.MaterialJob{{ID: f.matA, Chave: "materiais/aaaa", Tipo: "application/pdf"}},
		Parametros: paramsPadrao(),
	}
	if !reflect.DeepEqual(pl, want) {
		t.Errorf("payload = %+v, want %+v", pl, want)
	}
	// A fila leva só referências: nada de turma, professor ou aluno.
	var bruto map[string]any
	_ = json.Unmarshal(payload, &bruto)
	for _, k := range []string{"turma_id", "disciplina_id", "criado_por", "prova_id", "alunos"} {
		if _, ok := bruto[k]; ok {
			t.Errorf("payload não deveria ter %q", k)
		}
	}

	provasAntes, jobsAntes := f.contar(t, "provas"), f.contar(t, "jobs")
	// Material de outra turma, de outra disciplina, inexistente ou repetido: mesma recusa, nada gravado.
	for nome, ms := range map[string][]int64{
		"outra turma":      {f.matB},
		"outra disciplina": {f.matHistoriaA},
		"inexistente":      {999999},
		"repetido":         {f.matA, f.matA},
		"nenhum":           {},
	} {
		if _, err := f.svc.Criar(ctx, f.nova(paramsPadrao(), ms...)); !errors.Is(err, provas.ErrDadosInvalidos) {
			t.Errorf("material %s: err = %v, want ErrDadosInvalidos", nome, err)
		}
	}

	// Se gravar o job falha, a prova também não fica.
	if _, err := f.db.Exec(ctx, `
		CREATE FUNCTION teste_falha_job() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN RAISE EXCEPTION 'falha simulada'; END $$;
		CREATE TRIGGER teste_falha_job BEFORE INSERT ON jobs FOR EACH ROW EXECUTE FUNCTION teste_falha_job();`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.Criar(ctx, f.nova(paramsPadrao())); err == nil {
		t.Error("Criar com o INSERT do job falhando deveria falhar")
	}
	if n := f.contar(t, "provas"); n != provasAntes {
		t.Errorf("provas = %d, want %d (nada gravado sem o job)", n, provasAntes)
	}
	if n := f.contar(t, "jobs"); n != jobsAntes {
		t.Errorf("jobs = %d, want %d", n, jobsAntes)
	}
}

// Critério: o resultado do worker aparece como rascunho editável, sempre revisado
// pelo professor (nada confirma sozinho).
func TestResultadoDoWorkerViraRascunhoEditavel(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()

	p := f.criar(t)
	// Enquanto o worker trabalha, nem edição nem confirmação.
	f.simularWorker(t, p.ID, "running", "")
	if got, _ := f.svc.Obter(ctx, p.ID); got.Geracao != provas.GeracaoPendente {
		t.Errorf("geração com job running = %q, want pendente", got.Geracao)
	}
	if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "X", Questoes: questoesEditadas()}); !errors.Is(err, provas.ErrEmGeracao) {
		t.Errorf("Editar com job pendente: %v, want ErrEmGeracao", err)
	}
	if _, err := f.svc.Confirmar(ctx, p.ID, p.AtualizadoEm); !errors.Is(err, provas.ErrEmGeracao) {
		t.Errorf("Confirmar com job pendente: %v, want ErrEmGeracao", err)
	}

	f.simularWorker(t, p.ID, "done", resultadoValido)
	got, err := f.svc.Obter(ctx, p.ID)
	if err != nil {
		t.Fatalf("Obter: %v", err)
	}
	if got.Status != provas.Rascunho || got.Geracao != provas.GeracaoConcluida || got.ConfirmadaEm != nil {
		t.Errorf("depois do worker: status %q geração %q confirmada %v", got.Status, got.Geracao, got.ConfirmadaEm)
	}
	if got.IAModelo != "modelo-ficticio/v1" || got.IAVersaoPrompt != "draft_exam/v1" {
		t.Errorf("modelo/versão do prompt = %q/%q", got.IAModelo, got.IAVersaoPrompt)
	}
	wantQ := []provas.Questao{
		{Tipo: provas.Objetiva, Enunciado: "Quanto é 1/2 + 1/4?", Alternativas: []string{"1/4", "3/4", "2/6", "1"}, Gabarito: gabarito(1), Pontos: 1},
		{Tipo: provas.Discursiva, Enunciado: "Explique a soma de frações.", Criterio: "Cita denominador comum.", Pontos: 2.5},
	}
	if !reflect.DeepEqual(got.Questoes, wantQ) {
		t.Errorf("questões = %+v, want %+v", got.Questoes, wantQ)
	}
	// Ler de novo não importa de novo.
	if _, err := f.svc.Obter(ctx, p.ID); err != nil {
		t.Fatal(err)
	}
	if n := f.contar(t, "prova_questoes"); n != 2 {
		t.Errorf("prova_questoes = %d depois de duas leituras, want 2", n)
	}
	// A listagem também mostra a geração concluída.
	lista, err := f.svc.Listar(ctx, f.turmaA, f.mat)
	if err != nil || len(lista) != 1 || lista[0].Geracao != provas.GeracaoConcluida || lista[0].TotalQuestoes != 2 {
		t.Errorf("Listar = %+v, %v", lista, err)
	}

	// O professor revisa e edita.
	editada, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "Prova revisada", Questoes: questoesEditadas()})
	if err != nil {
		t.Fatalf("Editar: %v", err)
	}
	if editada.Titulo != "Prova revisada" || !reflect.DeepEqual(editada.Questoes, questoesEditadas()) || editada.Status != provas.Rascunho {
		t.Errorf("editada = %+v", editada)
	}
	if n := f.contar(t, "prova_questoes"); n != 2 {
		t.Errorf("prova_questoes = %d depois da edição, want 2", n)
	}
	// Editar de novo não traz o resultado da IA de volta.
	got, _ = f.svc.Obter(ctx, p.ID)
	if !reflect.DeepEqual(got.Questoes, questoesEditadas()) {
		t.Errorf("depois de reler, questões = %+v", got.Questoes)
	}
}

// Resultado do worker fora do contrato não vira dado: a geração falha, nenhuma
// questão é gravada e o rascunho continua editável à mão.
func TestResultadoInvalidoDoWorkerNaoGravaNada(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	objetiva := `{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a", "b"], "gabarito": 0, "pontos": 1}`
	envelope := func(questoes string) string {
		return `{"modelo": "m", "versao_prompt": "v1", "questoes": [` + questoes + `]}`
	}
	muitas := objetiva
	for range cfgTeste.MaxQuestoes {
		muitas += "," + objetiva
	}
	casos := map[string]string{
		"gabarito fora":       envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a", "b"], "gabarito": 2, "pontos": 1}`),
		"gabarito negativo":   envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a", "b"], "gabarito": -1, "pontos": 1}`),
		"sem gabarito":        envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a", "b"], "pontos": 1}`),
		"pontos zero":         envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a", "b"], "gabarito": 0, "pontos": 0}`),
		"pontos negativos":    envelope(`{"tipo": "discursiva", "enunciado": "E?", "criterio": "c", "pontos": -1}`),
		"pontos acima":        envelope(`{"tipo": "discursiva", "enunciado": "E?", "criterio": "c", "pontos": 11}`),
		"três casas":          envelope(`{"tipo": "discursiva", "enunciado": "E?", "criterio": "c", "pontos": 1.005}`),
		"campo extra":         envelope(`{"tipo": "discursiva", "enunciado": "E?", "criterio": "c", "pontos": 1, "nota_final": 10}`),
		"tipo desconhecido":   envelope(`{"tipo": "verdadeiro_falso", "enunciado": "E?", "pontos": 1}`),
		"uma alternativa":     envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a"], "gabarito": 0, "pontos": 1}`),
		"alternativa vazia":   envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a", " "], "gabarito": 0, "pontos": 1}`),
		"discursiva sem crit": envelope(`{"tipo": "discursiva", "enunciado": "E?", "pontos": 1}`),
		"discursiva com alt":  envelope(`{"tipo": "discursiva", "enunciado": "E?", "criterio": "c", "alternativas": ["a", "b"], "pontos": 1}`),
		"enunciado vazio":     envelope(`{"tipo": "discursiva", "enunciado": "", "criterio": "c", "pontos": 1}`),
		// \u0000 o próprio jsonb recusa; os demais controles chegam e a API recusa.
		"inversão bidi":         envelope(`{"tipo": "objetiva", "enunciado": "E?", "alternativas": ["a\u202e", "b"], "gabarito": 0, "pontos": 1}`),
		"caractere de controle": envelope(`{"tipo": "discursiva", "enunciado": "E\u0007", "criterio": "c", "pontos": 1}`),
		"sem questões":          envelope(``),
		"questões demais":       envelope(muitas),
		"sem modelo":            `{"versao_prompt": "v1", "questoes": [` + objetiva + `]}`,
		"sem versão":            `{"modelo": "m", "questoes": [` + objetiva + `]}`,
		"campo extra topo":      `{"modelo": "m", "versao_prompt": "v1", "questoes": [` + objetiva + `], "instrucoes": "x"}`,
		"não é objeto":          `"texto solto"`,
		"nulo":                  ``,
	}
	for nome, result := range casos {
		t.Run(nome, func(t *testing.T) {
			p := f.criar(t)
			f.simularWorker(t, p.ID, "done", result)
			got, err := f.svc.Obter(ctx, p.ID)
			if err != nil {
				t.Fatalf("Obter: %v", err)
			}
			if got.Geracao != provas.GeracaoFalhou || len(got.Questoes) != 0 || got.IAModelo != "" {
				t.Errorf("geração %q, %d questões, modelo %q; want falhou, 0, vazio", got.Geracao, len(got.Questoes), got.IAModelo)
			}
			if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "À mão", Questoes: questoesEditadas()}); err != nil {
				t.Errorf("Editar depois da falha: %v", err)
			}
		})
	}

	t.Run("job failed", func(t *testing.T) {
		p := f.criar(t)
		f.simularWorker(t, p.ID, "failed", "")
		got, _ := f.svc.Obter(ctx, p.ID)
		if got.Geracao != provas.GeracaoFalhou || got.Status != provas.Rascunho {
			t.Errorf("geração %q status %q", got.Geracao, got.Status)
		}
		if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "À mão", Questoes: questoesEditadas()}); err != nil {
			t.Errorf("Editar depois do job failed: %v", err)
		}
	})
}

// Critério: confirmar torna a prova imutável; edição após confirmar é recusada.
func TestConfirmarTornaImutavel(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	p := f.criarComResultado(t)

	c, err := f.svc.Confirmar(ctx, p.ID, p.AtualizadoEm)
	if err != nil {
		t.Fatalf("Confirmar: %v", err)
	}
	if c.Status != provas.Confirmada || c.ConfirmadaEm == nil {
		t.Errorf("confirmada = %+v", c)
	}
	if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "Mudou", Questoes: questoesEditadas()}); !errors.Is(err, provas.ErrConfirmada) {
		t.Errorf("Editar confirmada: %v, want ErrConfirmada", err)
	}
	if _, err := f.svc.Confirmar(ctx, p.ID, c.AtualizadoEm); !errors.Is(err, provas.ErrConfirmada) {
		t.Errorf("Confirmar de novo: %v, want ErrConfirmada", err)
	}
	got, _ := f.svc.Obter(ctx, p.ID)
	if got.Titulo != p.Titulo || !reflect.DeepEqual(got.Questoes, p.Questoes) {
		t.Errorf("prova confirmada mudou: %+v", got)
	}

	// Defesa em profundidade: nem uma consulta direta altera a prova confirmada.
	for _, sql := range []string{
		`UPDATE prova_questoes SET enunciado = 'alterado' WHERE prova_id = $1`,
		`DELETE FROM prova_questoes WHERE prova_id = $1`,
		`INSERT INTO prova_questoes (prova_id, ordem, tipo, enunciado, criterio, pontos)
		 VALUES ($1, 99, 'discursiva', 'nova', 'c', 1)`,
		`UPDATE provas SET titulo = 'alterado' WHERE id = $1`,
		`UPDATE provas SET status = 'rascunho', confirmada_em = NULL WHERE id = $1`,
		`DELETE FROM provas WHERE id = $1`,
	} {
		if _, err := f.db.Exec(ctx, sql, p.ID); err == nil {
			t.Errorf("o banco aceitou em prova confirmada: %s", sql)
		}
	}

	// Rascunho sem questões não se confirma.
	vazia := f.criar(t)
	f.simularWorker(t, vazia.ID, "failed", "")
	vazia, _ = f.svc.Obter(ctx, vazia.ID)
	if _, err := f.svc.Confirmar(ctx, vazia.ID, vazia.AtualizadoEm); !errors.Is(err, provas.ErrSemQuestoes) {
		t.Errorf("Confirmar sem questões: %v, want ErrSemQuestoes", err)
	}
	if _, err := f.svc.Confirmar(ctx, 999999, time.Now()); !errors.Is(err, provas.ErrNaoEncontrado) {
		t.Errorf("Confirmar inexistente: %v, want ErrNaoEncontrado", err)
	}
}

// Critério (versão na confirmação): confirmar exige o atualizado_em lido pelo
// cliente; se a prova mudou depois (outra aba editou), 409 e nada se confirma.
func TestConfirmarExigeVersaoAtual(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	p := f.criarComResultado(t)

	editada, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "Outra aba", Questoes: questoesEditadas()})
	if err != nil {
		t.Fatalf("Editar: %v", err)
	}
	if !editada.AtualizadoEm.After(p.AtualizadoEm) {
		t.Fatalf("edição não avançou atualizado_em: %v -> %v", p.AtualizadoEm, editada.AtualizadoEm)
	}
	for nome, v := range map[string]time.Time{
		"versão antiga":        p.AtualizadoEm,
		"versão zero":          {},
		"versão do futuro":     editada.AtualizadoEm.Add(time.Second),
		"versão sem os micros": editada.AtualizadoEm.Truncate(time.Second).Add(-time.Second),
	} {
		if _, err := f.svc.Confirmar(ctx, p.ID, v); !errors.Is(err, provas.ErrVersaoDesatualizada) {
			t.Errorf("Confirmar com %s: %v, want ErrVersaoDesatualizada", nome, err)
		}
	}
	if got, _ := f.svc.Obter(ctx, p.ID); got.Status != provas.Rascunho || got.Titulo != "Outra aba" {
		t.Errorf("confirmação recusada mudou a prova: %+v", got)
	}

	// A mesma instante em outro fuso é a mesma versão.
	local := editada.AtualizadoEm.In(time.FixedZone("BRT", -3*3600))
	c, err := f.svc.Confirmar(ctx, p.ID, local)
	if err != nil {
		t.Fatalf("Confirmar com a versão atual: %v", err)
	}
	if c.Status != provas.Confirmada {
		t.Errorf("status = %q, want confirmada", c.Status)
	}
	// Já confirmada: prova_confirmada vem antes da versão.
	if _, err := f.svc.Confirmar(ctx, p.ID, p.AtualizadoEm); !errors.Is(err, provas.ErrConfirmada) {
		t.Errorf("Confirmar confirmada com versão antiga: %v, want ErrConfirmada", err)
	}
}

// Se o worker termina entre o GET do cliente e a confirmação, a importação muda a
// versão: o cliente não confirma questões que nunca viu.
func TestConfirmarDepoisDaImportacaoExigeNovaLeitura(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	p := f.criar(t)
	f.simularWorker(t, p.ID, "done", resultadoValido)
	if _, err := f.svc.Confirmar(ctx, p.ID, p.AtualizadoEm); !errors.Is(err, provas.ErrVersaoDesatualizada) {
		t.Errorf("Confirmar com a versão de antes da importação: %v, want ErrVersaoDesatualizada", err)
	}
}

var tokenRe = regexp.MustCompile(`^[0-9a-f]{32}$`)

func (f *fixture) token(t *testing.T, provaID int64) string {
	t.Helper()
	var tok string
	if err := f.db.QueryRow(context.Background(), `SELECT qr_token FROM provas WHERE id = $1`, provaID).Scan(&tok); err != nil {
		t.Fatal(err)
	}
	return tok
}

// Critério: copiar para editar gera uma nova prova com novo token de QR.
func TestCopiarGeraNovaProvaComNovoToken(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	orig := f.criarComResultado(t)
	if _, err := f.svc.Confirmar(ctx, orig.ID, orig.AtualizadoEm); err != nil {
		t.Fatal(err)
	}

	copia, err := f.svc.Copiar(ctx, orig.ID, f.prof)
	if err != nil {
		t.Fatalf("Copiar: %v", err)
	}
	if copia.ID == orig.ID || copia.CopiadaDe == nil || *copia.CopiadaDe != orig.ID {
		t.Errorf("cópia: id %d copiada_de %v (original %d)", copia.ID, copia.CopiadaDe, orig.ID)
	}
	if copia.Status != provas.Rascunho || copia.Geracao != provas.GeracaoSemIA || copia.ConfirmadaEm != nil {
		t.Errorf("cópia: status %q geração %q", copia.Status, copia.Geracao)
	}
	if copia.TurmaID != orig.TurmaID || copia.DisciplinaID != orig.DisciplinaID || copia.Tipo != orig.Tipo ||
		copia.Titulo != orig.Titulo || !reflect.DeepEqual(copia.Questoes, orig.Questoes) {
		t.Errorf("cópia = %+v, original = %+v", copia, orig)
	}
	tOrig, tCopia := f.token(t, orig.ID), f.token(t, copia.ID)
	if !tokenRe.MatchString(tOrig) || !tokenRe.MatchString(tCopia) || tOrig == tCopia {
		t.Errorf("tokens: original %q, cópia %q (devem ser diferentes e aleatórios)", tOrig, tCopia)
	}

	// A cópia é editável; a original segue igual.
	if _, err := f.svc.Editar(ctx, copia.ID, provas.Edicao{Titulo: "Versão B", Questoes: questoesEditadas()}); err != nil {
		t.Errorf("Editar cópia: %v", err)
	}
	got, _ := f.svc.Obter(ctx, orig.ID)
	if got.Titulo != orig.Titulo || !reflect.DeepEqual(got.Questoes, orig.Questoes) || got.Status != provas.Confirmada {
		t.Errorf("original mudou: %+v", got)
	}
	if tok := f.token(t, orig.ID); tok != tOrig {
		t.Errorf("token da original mudou")
	}

	// Rascunho ainda em geração não se copia.
	pend := f.criar(t)
	if _, err := f.svc.Copiar(ctx, pend.ID, f.prof); !errors.Is(err, provas.ErrEmGeracao) {
		t.Errorf("Copiar em geração: %v, want ErrEmGeracao", err)
	}
}

// Critério: quantidades e formatos configuráveis. Cada pedido traz os seus tipos e
// quantidades (premissa de perguntas-abertas.md); a Config só impõe os tetos.
func TestQuantidadesEFormatosConfiguraveis(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	g := func(tipo provas.TipoQuestao, qtd, alt int, pontos float64) provas.GrupoQuestoes {
		return provas.GrupoQuestoes{Tipo: tipo, Quantidade: qtd, Alternativas: alt, Pontos: pontos}
	}
	aceitos := map[string][]provas.GrupoQuestoes{
		"só objetivas":         {g(provas.Objetiva, 5, 2, 1)},
		"só discursivas":       {g(provas.Discursiva, 2, 0, 5)},
		"mista":                {g(provas.Objetiva, 4, 5, 0.5), g(provas.Discursiva, 1, 0, 2.25)},
		"dois formatos":        {g(provas.Objetiva, 2, 3, 1), g(provas.Objetiva, 2, 4, 1)},
		"no teto de questões":  {g(provas.Objetiva, 10, 4, 1)},
		"no teto de pontos":    {g(provas.Discursiva, 1, 0, 10)},
		"teto de alternativas": {g(provas.Objetiva, 1, 5, 1)},
	}
	for nome, gs := range aceitos {
		if _, err := f.svc.Criar(ctx, f.nova(provas.Parametros{Questoes: gs})); err != nil {
			t.Errorf("%s: %v", nome, err)
		}
	}
	recusados := map[string][]provas.GrupoQuestoes{
		"nenhum grupo":           {},
		"quantidade zero":        {g(provas.Objetiva, 0, 4, 1)},
		"acima do teto":          {g(provas.Objetiva, 6, 4, 1), g(provas.Discursiva, 5, 0, 1)},
		"uma alternativa":        {g(provas.Objetiva, 1, 1, 1)},
		"alternativas demais":    {g(provas.Objetiva, 1, 6, 1)},
		"discursiva com alt":     {g(provas.Discursiva, 1, 4, 1)},
		"tipo desconhecido":      {g("verdadeiro_falso", 1, 0, 1)},
		"pontos zero":            {g(provas.Discursiva, 1, 0, 0)},
		"pontos acima do teto":   {g(provas.Discursiva, 1, 0, 10.5)},
		"pontos com três casas":  {g(provas.Discursiva, 1, 0, 1.125)},
		"quantidade negativa":    {g(provas.Discursiva, -1, 0, 1)},
		"objetiva sem alternat.": {g(provas.Objetiva, 1, 0, 1)},
	}
	for nome, gs := range recusados {
		if _, err := f.svc.Criar(ctx, f.nova(provas.Parametros{Questoes: gs})); !errors.Is(err, provas.ErrDadosInvalidos) {
			t.Errorf("%s: err = %v, want ErrDadosInvalidos", nome, err)
		}
	}

	// Tipo da prova (premissa: mesmo fluxo para atividade e estudo dirigido) e título.
	for _, tipo := range []provas.Tipo{provas.TipoProva, provas.TipoAtividade, provas.TipoEstudoDirigido} {
		n := f.nova(paramsPadrao())
		n.Tipo = tipo
		if p, err := f.svc.Criar(ctx, n); err != nil || p.Tipo != tipo {
			t.Errorf("tipo %q: %v", tipo, err)
		}
	}
	for nome, mudar := range map[string]func(*provas.NovaProva){
		"tipo inválido":   func(n *provas.NovaProva) { n.Tipo = "simulado" },
		"título vazio":    func(n *provas.NovaProva) { n.Titulo = "  " },
		"título longo":    func(n *provas.NovaProva) { n.Titulo = strings.Repeat("á", 201) },
		"título com nulo": func(n *provas.NovaProva) { n.Titulo = "Prova\x00" },
	} {
		n := f.nova(paramsPadrao())
		mudar(&n)
		if _, err := f.svc.Criar(ctx, n); !errors.Is(err, provas.ErrDadosInvalidos) {
			t.Errorf("%s: err = %v, want ErrDadosInvalidos", nome, err)
		}
	}

	// A edição respeita os mesmos tetos.
	p := f.criarComResultado(t)
	seis := questoesEditadas()
	seis[0].Alternativas = []string{"a", "b", "c", "d", "e", "f"}
	if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "T", Questoes: seis}); !errors.Is(err, provas.ErrDadosInvalidos) {
		t.Errorf("Editar com 6 alternativas: %v, want ErrDadosInvalidos", err)
	}

	// Outra configuração aceita o que esta recusa: os tetos são configuração, não código.
	maior := provas.New(f.db, provas.Config{MaxQuestoes: 60, MaxAlternativas: 6, MaxPontos: 20, MaxRascunhosPorHora: 1000})
	if _, err := maior.Criar(ctx, f.nova(provas.Parametros{Questoes: []provas.GrupoQuestoes{
		g(provas.Objetiva, 50, 6, 1), g(provas.Discursiva, 10, 0, 20),
	}})); err != nil {
		t.Errorf("config maior: %v", err)
	}
	if _, err := maior.Editar(ctx, p.ID, provas.Edicao{Titulo: "T", Questoes: seis}); err != nil {
		t.Errorf("config maior, 6 alternativas: %v", err)
	}
}

// Editar valida cada questão como o resultado da IA (mesma forma por tipo).
func TestEditarRecusaQuestaoMalformada(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	p := f.criarComResultado(t)
	casos := map[string]func(q []provas.Questao){
		"gabarito fora":        func(q []provas.Questao) { q[0].Gabarito = gabarito(3) },
		"objetiva sem gab.":    func(q []provas.Questao) { q[0].Gabarito = nil },
		"objetiva com crit.":   func(q []provas.Questao) { q[0].Criterio = "c" },
		"discursiva sem crit.": func(q []provas.Questao) { q[1].Criterio = "" },
		"discursiva com gab.":  func(q []provas.Questao) { q[1].Gabarito = gabarito(0) },
		"enunciado longo":      func(q []provas.Questao) { q[1].Enunciado = strings.Repeat("é", 5001) },
		"pontos zero":          func(q []provas.Questao) { q[1].Pontos = 0 },
		"tipo desconhecido":    func(q []provas.Questao) { q[1].Tipo = "outro" },
		"inversão bidi":        func(q []provas.Questao) { q[0].Alternativas[1] = "2/6\u202e" },
		"espaço de largura 0":  func(q []provas.Questao) { q[1].Enunciado = "Some\u200b 1/2" },
	}
	for nome, mudar := range casos {
		q := questoesEditadas()
		mudar(q)
		if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "T", Questoes: q}); !errors.Is(err, provas.ErrDadosInvalidos) {
			t.Errorf("%s: err = %v, want ErrDadosInvalidos", nome, err)
		}
	}
	muitas := make([]provas.Questao, cfgTeste.MaxQuestoes+1)
	for i := range muitas {
		muitas[i] = questoesEditadas()[1]
	}
	if _, err := f.svc.Editar(ctx, p.ID, provas.Edicao{Titulo: "T", Questoes: muitas}); !errors.Is(err, provas.ErrDadosInvalidos) {
		t.Errorf("questões demais: %v", err)
	}
	if _, err := f.svc.Editar(ctx, 999999, provas.Edicao{Titulo: "T", Questoes: questoesEditadas()}); !errors.Is(err, provas.ErrNaoEncontrado) {
		t.Errorf("Editar inexistente: %v", err)
	}
	// Nada disso mudou a prova.
	got, _ := f.svc.Obter(ctx, p.ID)
	if !reflect.DeepEqual(got.Questoes, p.Questoes) {
		t.Errorf("edições recusadas mudaram a prova: %+v", got.Questoes)
	}
}

func TestAlvo(t *testing.T) {
	f := novaFixture(t)
	p := f.criar(t)
	turma, disc, err := f.svc.Alvo(context.Background(), p.ID)
	if err != nil || turma != f.turmaA || disc != f.mat {
		t.Errorf("Alvo = %d, %d, %v", turma, disc, err)
	}
	if _, _, err := f.svc.Alvo(context.Background(), 999999); !errors.Is(err, provas.ErrNaoEncontrado) {
		t.Errorf("Alvo inexistente: %v", err)
	}
}

// Defesa em profundidade além da regra 5: em qualquer status a identidade da
// prova não muda (a política lê turma e disciplina antes da transação).
func TestIdentidadeDaProvaNaoMuda(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	p := f.criarComResultado(t)
	outra := f.criarComResultado(t)
	if _, err := f.db.Exec(ctx, `UPDATE prova_questoes SET prova_id = $2 WHERE prova_id = $1`, p.ID, outra.ID); err == nil {
		t.Error("o banco aceitou mover questões para outra prova")
	}
	for _, sql := range []string{
		`UPDATE provas SET turma_id = (SELECT id FROM turmas WHERE id <> turma_id LIMIT 1) WHERE id = $1`,
		`UPDATE provas SET qr_token = repeat('0', 32) WHERE id = $1`,
		`UPDATE provas SET criado_por = criado_por + 1 WHERE id = $1`,
		`UPDATE provas SET rascunho_job_id = NULL, geracao = 'sem_ia' WHERE id = $1`,
	} {
		if _, err := f.db.Exec(ctx, sql, p.ID); err == nil {
			t.Errorf("o banco aceitou num rascunho: %s", sql)
		}
	}
}

// Fora da API, confirmar e mexer nas questões ficam em série: com um INSERT de
// questão aberto, o UPDATE que confirma espera (aqui, estoura o lock_timeout).
func TestTriggerSerializaConfirmacaoEQuestoes(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	p := f.criarComResultado(t)
	tx1, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx1.Rollback(ctx) }()
	if _, err := tx1.Exec(ctx, `INSERT INTO prova_questoes (prova_id, ordem, tipo, enunciado, criterio, pontos)
		VALUES ($1, 99, 'discursiva', 'nova', 'c', 1)`, p.ID); err != nil {
		t.Fatal(err)
	}
	tx2, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx2.Rollback(ctx) }()
	if _, err := tx2.Exec(ctx, `SET LOCAL lock_timeout = '300ms'`); err != nil {
		t.Fatal(err)
	}
	if _, err := tx2.Exec(ctx, `UPDATE provas SET status = 'confirmada', confirmada_em = now() WHERE id = $1`, p.ID); err == nil {
		t.Error("confirmar com INSERT de questão em aberto deveria esperar o lock")
	}
}

// novoProfessor cria outro professor fictício (sem vínculo: o serviço não checa
// vínculo, isso é da política).
func (f *fixture) novoProfessor(t *testing.T, usuario string) int64 {
	t.Helper()
	var id int64
	if err := f.db.QueryRow(context.Background(),
		`INSERT INTO usuarios (usuario, email, senha_hash, email_confirmado_em)
		 VALUES ($1, $1 || '@example.com', 'x', now()) RETURNING id`, usuario).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// Critério (limite de rascunhos): cada professor pede no máximo N rascunhos de IA
// por hora (janela deslizante). Acima disso, ErrLimiteRascunhos, nada é gravado e o
// erro diz quanto esperar. Pedido inválido e cópia não contam; outro professor
// tem a própria cota.
func TestLimiteDeRascunhosPorHora(t *testing.T) {
	f := novaFixture(t)
	cfg := cfgTeste
	cfg.MaxRascunhosPorHora = 3
	svc := provas.New(f.db, cfg)
	ctx := context.Background()

	// Pedido inválido não consome a cota.
	if _, err := svc.Criar(ctx, f.nova(paramsPadrao(), f.matB)); !errors.Is(err, provas.ErrDadosInvalidos) {
		t.Fatalf("Criar inválido: %v", err)
	}
	var primeira provas.Prova
	for i := range 3 {
		p, err := svc.Criar(ctx, f.nova(paramsPadrao()))
		if err != nil {
			t.Fatalf("pedido %d: %v", i+1, err)
		}
		if i == 0 {
			primeira = p
		}
	}
	provasAntes, jobsAntes := f.contar(t, "provas"), f.contar(t, "jobs")
	_, err := svc.Criar(ctx, f.nova(paramsPadrao()))
	if !errors.Is(err, provas.ErrLimiteRascunhos) {
		t.Fatalf("4º pedido: %v, want ErrLimiteRascunhos", err)
	}
	var lim *provas.LimiteError
	if !errors.As(err, &lim) || lim.Espera <= 59*time.Minute || lim.Espera > time.Hour {
		t.Errorf("espera = %+v, want perto de 1h", lim)
	}
	if f.contar(t, "provas") != provasAntes || f.contar(t, "jobs") != jobsAntes {
		t.Error("pedido acima do limite gravou prova ou job")
	}

	// Cópia não chama a IA: não conta nem é barrada.
	f.simularWorker(t, primeira.ID, "failed", "")
	if _, err := svc.Copiar(ctx, primeira.ID, f.prof); err != nil {
		t.Errorf("Copiar com a cota cheia: %v", err)
	}
	// Outro professor tem a própria cota.
	outro := f.nova(paramsPadrao())
	outro.CriadoPor = f.novoProfessor(t, "prof.outro")
	if _, err := svc.Criar(ctx, outro); err != nil {
		t.Errorf("Criar de outro professor: %v", err)
	}

	// Janela deslizante: o pedido mais antigo com 50 min deixa esperar ~10 min; com
	// mais de 1 h, libera uma vaga.
	if _, err := f.db.Exec(ctx, `UPDATE provas SET criado_em = now() - interval '50 minutes' WHERE id = $1`, primeira.ID); err != nil {
		t.Fatal(err)
	}
	_, err = svc.Criar(ctx, f.nova(paramsPadrao()))
	if !errors.As(err, &lim) || lim.Espera < 9*time.Minute || lim.Espera > 11*time.Minute {
		t.Errorf("com o mais antigo de 50 min: %v, want espera ~10 min", err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE provas SET criado_em = now() - interval '61 minutes' WHERE id = $1`, primeira.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.Criar(ctx, f.nova(paramsPadrao())); err != nil {
		t.Errorf("Criar depois que a janela andou: %v", err)
	}
	if _, err := svc.Criar(ctx, f.nova(paramsPadrao())); !errors.Is(err, provas.ErrLimiteRascunhos) {
		t.Errorf("Criar acima do limite de novo: %v, want ErrLimiteRascunhos", err)
	}
}

// Pedidos simultâneos não furam o limite: exatamente N passam.
func TestLimiteDeRascunhosSobConcorrencia(t *testing.T) {
	f := novaFixture(t)
	cfg := cfgTeste
	cfg.MaxRascunhosPorHora = 3
	svc := provas.New(f.db, cfg)
	var wg sync.WaitGroup
	var mu sync.Mutex
	ok, barrados := 0, 0
	for range 10 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := svc.Criar(context.Background(), f.nova(paramsPadrao()))
			mu.Lock()
			defer mu.Unlock()
			switch {
			case err == nil:
				ok++
			case errors.Is(err, provas.ErrLimiteRascunhos):
				barrados++
			default:
				t.Errorf("Criar: %v", err)
			}
		}()
	}
	wg.Wait()
	if ok != 3 || barrados != 7 {
		t.Errorf("concorrência: %d aceitos, %d barrados, want 3 e 7", ok, barrados)
	}
}

// Sem configuração, o limite é o padrão (10 por hora).
func TestLimiteDeRascunhosPadrao(t *testing.T) {
	f := novaFixture(t)
	cfg := cfgTeste
	cfg.MaxRascunhosPorHora = 0
	svc := provas.New(f.db, cfg)
	ctx := context.Background()
	for i := range provas.PadraoRascunhosPorHora {
		if _, err := svc.Criar(ctx, f.nova(paramsPadrao())); err != nil {
			t.Fatalf("pedido %d: %v", i+1, err)
		}
	}
	if _, err := svc.Criar(ctx, f.nova(paramsPadrao())); !errors.Is(err, provas.ErrLimiteRascunhos) {
		t.Errorf("pedido %d: %v, want ErrLimiteRascunhos", provas.PadraoRascunhosPorHora+1, err)
	}
}

// Quem espera o lock do limite espera pouco: com o lock preso (outra transação do
// mesmo professor parada), o pedido desiste em ~2 s com ErrLimiteRascunhos, sem
// segurar a conexão do pool por tempo indeterminado.
func TestLimiteDeRascunhosNaoEsperaParaSempre(t *testing.T) {
	f := novaFixture(t)
	ctx := context.Background()
	tx, err := f.db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(7202606, hashtext($1::bigint::text))`, f.prof); err != nil {
		t.Fatal(err)
	}
	inicio := time.Now()
	_, err = f.svc.Criar(ctx, f.nova(paramsPadrao()))
	var lim *provas.LimiteError
	if !errors.As(err, &lim) || lim.Espera < time.Second || lim.Espera > 5*time.Second {
		t.Errorf("Criar com o lock preso: %v, want LimiteError com espera curta", err)
	}
	if d := time.Since(inicio); d > 5*time.Second {
		t.Errorf("esperou %v pelo lock", d)
	}
	if n := f.contar(t, "provas"); n != 0 {
		t.Errorf("provas gravadas = %d", n)
	}
}
