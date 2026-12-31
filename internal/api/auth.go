package api

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"net/http"
	"net/mail"
	"strings"
	"time"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

const tokenLifetime = 24 * time.Hour

var errUnauthorized = httpError{http.StatusUnauthorized, "unauthorized", "sign in with a valid token"}

type tokenResponse struct {
	Token string     `json:"token"`
	User  store.User `json:"user"`
}

func (s *Server) issueToken(r *http.Request, u store.User) (tokenResponse, error) {
	token := rand.Text() + rand.Text()
	hash := sha256.Sum256([]byte(token))
	err := s.store.CreateSession(r.Context(), u.ID, hash[:], time.Now().Add(tokenLifetime))
	return tokenResponse{token, u}, err
}

// tokenHash returns the stored form of the request's token, or nil without one.
func tokenHash(r *http.Request) []byte {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return nil
	}
	hash := sha256.Sum256([]byte(raw))
	return hash[:]
}

// authenticate loads the user on every request, so role changes apply at once.
func (s *Server) authenticate(r *http.Request) (store.User, error) {
	hash := tokenHash(r)
	if hash == nil {
		return store.User{}, errUnauthorized
	}
	u, err := s.store.UserBySession(r.Context(), hash)
	if errors.Is(err, store.ErrNotFound) {
		err = errUnauthorized
	}
	return u, err
}

func (s *Server) logout(r *http.Request, _ store.User) (int, any, error) {
	return http.StatusNoContent, nil, s.store.DeleteSession(r.Context(), tokenHash(r))
}

// NormalizeEmail validates an email address and lower-cases it.
func NormalizeEmail(raw string) (string, error) {
	email := strings.ToLower(strings.TrimSpace(raw))
	a, err := mail.ParseAddress(email)
	if err != nil || a.Address != email || len(email) > 254 {
		return "", badRequest("email is not valid")
	}
	return email, nil
}

// register creates customers only. Admins, or the create-user command, grant other roles.
func (s *Server) register(r *http.Request) (int, any, error) {
	in, err := decode[struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	if in.Email, err = NormalizeEmail(in.Email); err != nil {
		return 0, nil, err
	}
	if err = text("name", &in.Name, 1, 100); err != nil {
		return 0, nil, err
	}
	if err = s.limit(r, limitKey("ip", s.clientIP(r)), maxPerIP); err != nil {
		return 0, nil, err
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		return 0, nil, err
	}
	u, err := s.store.CreateUser(r.Context(), in.Email, in.Name, hash, store.RoleCustomer)
	if err != nil {
		return 0, nil, err
	}
	res, err := s.issueToken(r, u)
	return http.StatusCreated, res, err
}

func (s *Server) login(r *http.Request) (int, any, error) {
	in, err := decode[struct {
		Email    string `json:"email"`
		Password string `json:"password"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	wrong := httpError{http.StatusUnauthorized, "unauthorized", "wrong email or password"}
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return 0, nil, wrong
	}
	// Counting before the password check stops a burst from slipping past the limit.
	ip := s.clientIP(r)
	pair := limitKey("ip+email", ip, email)
	if err = s.limit(r, pair, maxPerIPAndEmail); err != nil {
		return 0, nil, err
	}
	if err = s.limit(r, limitKey("ip", ip), maxPerIP); err != nil {
		return 0, nil, err
	}
	if err = s.limit(r, limitKey("email", email), maxPerEmail); err != nil {
		return 0, nil, err
	}
	u, err := s.store.UserByEmail(r.Context(), email)
	if errors.Is(err, store.ErrNotFound) {
		checkPassword(dummyHash, in.Password)
		return 0, nil, wrong
	}
	if err != nil {
		return 0, nil, err
	}
	if !checkPassword(u.PasswordHash, in.Password) {
		return 0, nil, wrong
	}
	if err = s.store.ClearAttempts(r.Context(), pair); err != nil {
		return 0, nil, err
	}
	res, err := s.issueToken(r, u)
	return http.StatusOK, res, err
}

func (s *Server) me(_ *http.Request, u store.User) (int, any, error) {
	return http.StatusOK, u, nil
}

func (s *Server) listUsers(r *http.Request, _ store.User) (int, any, error) {
	p, err := page(r)
	if err != nil {
		return 0, nil, err
	}
	users, err := s.store.ListUsers(r.Context(), p)
	return http.StatusOK, users, err
}

func (s *Server) setUserRole(r *http.Request, admin store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decode[struct {
		Role string `json:"role"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	switch in.Role {
	case store.RoleCustomer, store.RoleOwner, store.RoleDriver, store.RoleAdmin:
	default:
		return 0, nil, badRequest("role must be customer, owner, driver or admin")
	}
	if id == admin.ID {
		return 0, nil, store.ConflictError("you cannot change your own role")
	}
	u, err := s.store.SetUserRole(r.Context(), id, in.Role)
	return http.StatusOK, u, err
}
