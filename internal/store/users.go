package store

import (
	"context"
	"time"
)

const (
	RoleCustomer = "customer"
	RoleOwner    = "owner"
	RoleDriver   = "driver"
	RoleAdmin    = "admin"
)

type User struct {
	ID           int64     `json:"id"`
	Email        string    `json:"email"`
	Name         string    `json:"name"`
	PasswordHash string    `json:"-"`
	Role         string    `json:"role"`
	CreatedAt    time.Time `json:"created_at"`
}

const userCols = `id, email, name, password_hash, role, created_at`

func (s *Store) CreateUser(ctx context.Context, email, name, hash, role string) (User, error) {
	u, err := one[User](ctx, s.db, `INSERT INTO users (email, name, password_hash, role)
		VALUES ($1, $2, $3, $4) RETURNING `+userCols, email, name, hash, role)
	if isUniqueViolation(err) {
		err = ConflictError("that email is already registered")
	}
	return u, err
}

func (s *Store) UserByEmail(ctx context.Context, email string) (User, error) {
	return one[User](ctx, s.db, `SELECT `+userCols+` FROM users WHERE email = $1`, email)
}

func (s *Store) UserByID(ctx context.Context, id int64) (User, error) {
	return one[User](ctx, s.db, `SELECT `+userCols+` FROM users WHERE id = $1`, id)
}

func (s *Store) ListUsers(ctx context.Context, p Page) ([]User, error) {
	return many[User](ctx, s.db, `SELECT `+userCols+` FROM users ORDER BY id LIMIT $1 OFFSET $2`, p.Limit, p.Offset)
}

func (s *Store) SetUserRole(ctx context.Context, id int64, role string) (User, error) {
	return one[User](ctx, s.db, `UPDATE users SET role = $2 WHERE id = $1 RETURNING `+userCols, id, role)
}

// EnsureAdmin creates the first admin account. An existing account is left alone.
func (s *Store) EnsureAdmin(ctx context.Context, email, hash string) error {
	_, err := s.db.Exec(ctx, `INSERT INTO users (email, name, password_hash, role)
		VALUES ($1, 'Admin', $2, 'admin') ON CONFLICT (email) DO NOTHING`, email, hash)
	return err
}
