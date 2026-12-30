package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// CreateSession records a login and clears the user's expired ones.
func (s *Store) CreateSession(ctx context.Context, userID int64, tokenHash []byte, expires time.Time) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1 AND expires_at <= now()`, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `INSERT INTO sessions (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`,
			tokenHash, userID, expires)
		return err
	})
}

// UserBySession returns ErrNotFound if the session is unknown, expired or logged out.
func (s *Store) UserBySession(ctx context.Context, tokenHash []byte) (User, error) {
	return one[User](ctx, s.db, `SELECT `+userCols+` FROM users WHERE id =
		(SELECT user_id FROM sessions WHERE token_hash = $1 AND expires_at > now())`, tokenHash)
}

func (s *Store) DeleteSession(ctx context.Context, tokenHash []byte) error {
	_, err := s.db.Exec(ctx, `DELETE FROM sessions WHERE token_hash = $1`, tokenHash)
	return err
}
