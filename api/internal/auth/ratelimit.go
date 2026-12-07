package auth

import (
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

// rateLockClass namespaces the advisory locks of the attempt limit (two-key form,
// which does not overlap the single-key lock used by migrations).
const rateLockClass = 7_202_602

// reserveAttempt checks the limits and, when not blocked, records a failure for
// both keys before the password is verified. Check and record happen under a
// per-key advisory lock in one transaction, so concurrent requests cannot all read
// "zero failures" and get through. The caller releases the reservation when the
// password turns out to be right. The key is the typed username, not the user id,
// so the limit behaves the same for users that do not exist.
func (s *Service) reserveAttempt(ctx context.Context, now time.Time, userKey, ipKey string) (ids []int64, blocked bool, err error) {
	cutoff := now.Add(-s.cfg.FailureWindow)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		keys := []string{userKey, ipKey}
		slices.Sort(keys) // fixed order: no deadlock between two requests
		for _, k := range keys {
			if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, rateLockClass, k); err != nil {
				return fmt.Errorf("auth: lock attempts: %w", err)
			}
		}
		var userFails, ipFails int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FILTER (WHERE chave = $1), count(*) FILTER (WHERE chave = $2)
			 FROM tentativas_login WHERE chave IN ($1, $2) AND em > $3`,
			userKey, ipKey, cutoff).Scan(&userFails, &ipFails); err != nil {
			return fmt.Errorf("auth: count failures: %w", err)
		}
		if userFails >= s.cfg.MaxFailuresPerUser || ipFails >= s.cfg.MaxFailuresPerIP {
			blocked = true
			return nil
		}
		if _, err := tx.Exec(ctx,
			`DELETE FROM tentativas_login WHERE chave IN ($1, $2) AND em <= $3`, userKey, ipKey, cutoff); err != nil {
			return fmt.Errorf("auth: prune failures: %w", err)
		}
		rows, err := tx.Query(ctx,
			`INSERT INTO tentativas_login (chave, em) VALUES ($1, $3), ($2, $3) RETURNING id`, userKey, ipKey, now)
		if err != nil {
			return fmt.Errorf("auth: record attempt: %w", err)
		}
		ids, err = pgx.CollectRows(rows, pgx.RowTo[int64])
		if err != nil {
			return fmt.Errorf("auth: record attempt: %w", err)
		}
		return nil
	})
	return ids, blocked, err
}

// recordRequest counts one request for key and reports whether key had already
// reached max in the last window (then nothing is recorded). Every request counts,
// not only failures: it is meant for routes whose answer is always the same.
func (s *Service) recordRequest(ctx context.Context, now time.Time, key string, maxN int, window time.Duration) (blocked bool, err error) {
	cutoff := now.Add(-window)
	err = pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, hashtext($2))`, rateLockClass, key); err != nil {
			return fmt.Errorf("auth: lock requests: %w", err)
		}
		var n int
		if err := tx.QueryRow(ctx,
			`SELECT count(*) FROM tentativas_login WHERE chave = $1 AND em > $2`, key, cutoff).Scan(&n); err != nil {
			return fmt.Errorf("auth: count requests: %w", err)
		}
		if n >= maxN {
			blocked = true
			return nil
		}
		if _, err := tx.Exec(ctx, `DELETE FROM tentativas_login WHERE chave = $1 AND em <= $2`, key, cutoff); err != nil {
			return fmt.Errorf("auth: prune requests: %w", err)
		}
		if _, err := tx.Exec(ctx, `INSERT INTO tentativas_login (chave, em) VALUES ($1, $2)`, key, now); err != nil {
			return fmt.Errorf("auth: record request: %w", err)
		}
		return nil
	})
	return blocked, err
}

// releaseAttempt removes a reservation (the attempt was not a failure).
func (s *Service) releaseAttempt(ctx context.Context, ids []int64) error {
	if _, err := s.db.Exec(ctx, `DELETE FROM tentativas_login WHERE id = ANY($1)`, ids); err != nil {
		return fmt.Errorf("auth: release attempt: %w", err)
	}
	return nil
}
