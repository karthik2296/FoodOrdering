package store

import (
	"context"
	"time"
)

// Attempt counts one attempt against key and returns how many there have been in
// the current window. Counts live in the database so that all instances share them.
func (s *Store) Attempt(ctx context.Context, key string, window time.Duration) (int, error) {
	if _, err := s.db.Exec(ctx, `DELETE FROM rate_limits WHERE key IN
		(SELECT key FROM rate_limits WHERE reset_at <= now() LIMIT 100 FOR UPDATE SKIP LOCKED)`); err != nil {
		return 0, err
	}
	var n int
	err := s.db.QueryRow(ctx, `INSERT INTO rate_limits AS r VALUES ($1, 1, now() + $2::interval)
		ON CONFLICT (key) DO UPDATE SET
			attempts = CASE WHEN r.reset_at <= now() THEN 1 ELSE r.attempts + 1 END,
			reset_at = CASE WHEN r.reset_at <= now() THEN EXCLUDED.reset_at ELSE r.reset_at END
		RETURNING attempts`, key, window).Scan(&n)
	return n, err
}

func (s *Store) ClearAttempts(ctx context.Context, key string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM rate_limits WHERE key = $1`, key)
	return err
}
