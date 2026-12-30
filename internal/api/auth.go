package api

import (
	"errors"
	"net/http"
	"net/mail"
	"strconv"
	"strings"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"golang.org/x/crypto/bcrypt"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

const tokenLifetime = 24 * time.Hour

var errUnauthorized = httpError{http.StatusUnauthorized, "sign in with a valid token"}

// dummyHash is compared when an email is unknown, so that login takes the same
// time either way and does not reveal which emails have accounts.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("unused"), bcrypt.DefaultCost)

type tokenResponse struct {
	Token string     `json:"token"`
	User  store.User `json:"user"`
}

func (s *Server) issueToken(u store.User) (tokenResponse, error) {
	now := time.Now()
	token, err := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.RegisteredClaims{
		Subject:   strconv.FormatInt(u.ID, 10),
		IssuedAt:  jwt.NewNumericDate(now),
		ExpiresAt: jwt.NewNumericDate(now.Add(tokenLifetime)),
	}).SignedString(s.secret)
	return tokenResponse{token, u}, err
}

// authenticate loads the user on every request, so role changes apply at once.
func (s *Server) authenticate(r *http.Request) (store.User, error) {
	raw, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return store.User{}, errUnauthorized
	}
	var claims jwt.RegisteredClaims
	_, err := jwt.ParseWithClaims(raw, &claims, func(*jwt.Token) (any, error) { return s.secret, nil },
		jwt.WithValidMethods([]string{"HS256"}), jwt.WithExpirationRequired())
	if err != nil {
		return store.User{}, errUnauthorized
	}
	id, err := strconv.ParseInt(claims.Subject, 10, 64)
	if err != nil {
		return store.User{}, errUnauthorized
	}
	u, err := s.store.UserByID(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		err = errUnauthorized
	}
	return u, err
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

func HashPassword(password string) (string, error) {
	if len(password) < 8 || len(password) > 72 { // 72 bytes is bcrypt's limit
		return "", badRequest("password must be 8 to 72 bytes")
	}
	hash, err := bcrypt.GenerateFromPassword([]byte(password), bcrypt.DefaultCost)
	return string(hash), err
}

func (s *Server) register(r *http.Request) (int, any, error) {
	in, err := decode[struct {
		Email    string `json:"email"`
		Name     string `json:"name"`
		Password string `json:"password"`
		Role     string `json:"role"`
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
	// Drivers see customer addresses, so an admin has to grant that role.
	switch in.Role {
	case "":
		in.Role = store.RoleCustomer
	case store.RoleCustomer, store.RoleOwner:
	default:
		return 0, nil, badRequest("role must be customer or owner")
	}
	hash, err := HashPassword(in.Password)
	if err != nil {
		return 0, nil, err
	}
	u, err := s.store.CreateUser(r.Context(), in.Email, in.Name, hash, in.Role)
	if err != nil {
		return 0, nil, err
	}
	res, err := s.issueToken(u)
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
	wrong := httpError{http.StatusUnauthorized, "wrong email or password"}
	email, err := NormalizeEmail(in.Email)
	if err != nil {
		return 0, nil, wrong
	}
	u, err := s.store.UserByEmail(r.Context(), email)
	if errors.Is(err, store.ErrNotFound) {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(in.Password))
		return 0, nil, wrong
	}
	if err != nil {
		return 0, nil, err
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), []byte(in.Password)) != nil {
		return 0, nil, wrong
	}
	res, err := s.issueToken(u)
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
