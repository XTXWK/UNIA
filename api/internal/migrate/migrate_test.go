package migrate_test

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/migrate"
	"github.com/Vitorio-Pereira/Rubrica-Platform/api/internal/testdb"
)

// freshDB creates an empty database for one test (see internal/testdb).
func freshDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return testdb.Fresh(t)
}

func discard() *slog.Logger { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestUpFromScratchCreatesJobsTable(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()

	if err := migrate.Up(ctx, pool, discard()); err != nil {
		t.Fatalf("Up: %v", err)
	}

	for _, table := range []string{"schema_migrations", "jobs"} {
		var exists bool
		err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)`,
			table).Scan(&exists)
		if err != nil || !exists {
			t.Fatalf("table %s should exist (err=%v)", table, err)
		}
	}

	rows, err := pool.Query(ctx,
		`SELECT column_name FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'jobs'`)
	if err != nil {
		t.Fatalf("query columns: %v", err)
	}
	got, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatalf("collect columns: %v", err)
	}
	// Columns from docs/spec/jobs.md.
	want := []string{
		"id", "tipo", "status", "payload", "result", "erro", "tentativas", "max_tentativas",
		"locked_until", "run_after", "created_at", "updated_at",
	}
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("jobs columns = %v, want %v", got, want)
	}
}

func TestJobsDefaultsAndConstraints(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, pool, discard()); err != nil {
		t.Fatalf("Up: %v", err)
	}

	var (
		id                        int64
		status, payload           string
		tentativas, maxTentativas int
		runAfter                  time.Time
	)
	err := pool.QueryRow(ctx,
		`INSERT INTO jobs (tipo) VALUES ('test')
		 RETURNING id, status, payload::text, tentativas, max_tentativas, run_after`).
		Scan(&id, &status, &payload, &tentativas, &maxTentativas, &runAfter)
	if err != nil {
		t.Fatalf("insert job: %v", err)
	}
	if status != "pending" || payload != "{}" || tentativas != 0 || maxTentativas != 3 {
		t.Errorf("defaults: status=%s payload=%s tentativas=%d max=%d", status, payload, tentativas, maxTentativas)
	}
	if time.Since(runAfter) > time.Minute {
		t.Errorf("run_after default should be now(), got %v", runAfter)
	}

	_, err = pool.Exec(ctx, `INSERT INTO jobs (tipo, status) VALUES ('test', 'xyz')`)
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != "23514" {
		t.Fatalf("invalid status should violate CHECK (23514), got %v", err)
	}
}

func TestUpIsIdempotent(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, pool, discard()); err != nil {
		t.Fatalf("first Up: %v", err)
	}
	if err := migrate.Up(ctx, pool, discard()); err != nil {
		t.Fatalf("second Up: %v", err)
	}
	var applied int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM schema_migrations`).Scan(&applied); err != nil {
		t.Fatalf("count: %v", err)
	}
	files, err := migrate.Files()
	if err != nil {
		t.Fatalf("Files: %v", err)
	}
	if applied != len(files) {
		t.Fatalf("schema_migrations has %d rows, want %d", applied, len(files))
	}
}

func TestUpCreatesAuthTables(t *testing.T) {
	pool := freshDB(t)
	ctx := context.Background()
	if err := migrate.Up(ctx, pool, discard()); err != nil {
		t.Fatalf("Up: %v", err)
	}
	for _, table := range []string{"usuarios", "convites", "confirmacoes_email", "sessoes", "tentativas_login", "turmas", "disciplinas", "vinculos"} {
		var exists bool
		err := pool.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM information_schema.tables WHERE table_schema = 'public' AND table_name = $1)`,
			table).Scan(&exists)
		if err != nil || !exists {
			t.Errorf("table %s should exist (err=%v)", table, err)
		}
	}
}
