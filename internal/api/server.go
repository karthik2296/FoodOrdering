// Package api exposes the store over HTTP as JSON.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

type Server struct {
	store  *store.Store
	secret []byte
	log    *slog.Logger
}

func New(s *store.Store, jwtSecret string, log *slog.Logger) http.Handler {
	srv := &Server{store: s, secret: []byte(jwtSecret), log: log}
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", srv.wrap(srv.health))

	mux.HandleFunc("POST /v1/auth/register", srv.wrap(srv.register))
	mux.HandleFunc("POST /v1/auth/login", srv.wrap(srv.login))
	mux.HandleFunc("GET /v1/me", srv.auth(srv.me))

	mux.HandleFunc("GET /v1/restaurants", srv.wrap(srv.listRestaurants))
	mux.HandleFunc("GET /v1/restaurants/{id}", srv.wrap(srv.getRestaurant))
	mux.HandleFunc("GET /v1/restaurants/{id}/menu", srv.wrap(srv.getMenu))
	mux.HandleFunc("POST /v1/restaurants", srv.auth(srv.createRestaurant, store.RoleOwner, store.RoleAdmin))
	mux.HandleFunc("PATCH /v1/restaurants/{id}", srv.auth(srv.updateRestaurant))
	mux.HandleFunc("POST /v1/restaurants/{id}/menu", srv.auth(srv.createMenuItem))
	mux.HandleFunc("PATCH /v1/menu-items/{id}", srv.auth(srv.updateMenuItem))
	mux.HandleFunc("DELETE /v1/menu-items/{id}", srv.auth(srv.deleteMenuItem))

	mux.HandleFunc("GET /v1/cart", srv.auth(srv.getCart))
	mux.HandleFunc("DELETE /v1/cart", srv.auth(srv.clearCart))
	mux.HandleFunc("PUT /v1/cart/items/{id}", srv.auth(srv.setCartItem))
	mux.HandleFunc("DELETE /v1/cart/items/{id}", srv.auth(srv.removeCartItem))

	mux.HandleFunc("POST /v1/orders", srv.auth(srv.checkout))
	mux.HandleFunc("GET /v1/orders", srv.auth(srv.listOrders))
	mux.HandleFunc("GET /v1/orders/{id}", srv.auth(srv.getOrder))
	mux.HandleFunc("POST /v1/orders/{id}/status", srv.auth(srv.updateOrderStatus))

	mux.HandleFunc("GET /v1/deliveries/available", srv.auth(srv.availableDeliveries, store.RoleDriver, store.RoleAdmin))
	mux.HandleFunc("POST /v1/deliveries/{id}/claim", srv.auth(srv.claimDelivery, store.RoleDriver))

	mux.HandleFunc("GET /v1/admin/users", srv.auth(srv.listUsers, store.RoleAdmin))
	mux.HandleFunc("PATCH /v1/admin/users/{id}", srv.auth(srv.setUserRole, store.RoleAdmin))

	return srv.middleware(mux)
}

// httpError is an error whose message may be shown to the client.
type httpError struct {
	status  int
	message string
}

func (e httpError) Error() string { return e.message }

func badRequest(format string, args ...any) error {
	return httpError{http.StatusBadRequest, fmt.Sprintf(format, args...)}
}

// handler returns the status and body to send, or an error.
type handler func(r *http.Request) (int, any, error)

type userHandler func(r *http.Request, u store.User) (int, any, error)

func (s *Server) wrap(h handler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		status, body, err := h(r)
		if err != nil {
			status, body = s.errorResponse(r, err)
		}
		if body == nil {
			w.WriteHeader(status)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if err := json.NewEncoder(w).Encode(body); err != nil {
			s.log.Warn("write response", "err", err)
		}
	}
}

// auth requires a valid token and, if roles are given, one of those roles.
func (s *Server) auth(h userHandler, roles ...string) http.HandlerFunc {
	return s.wrap(func(r *http.Request) (int, any, error) {
		u, err := s.authenticate(r)
		if err != nil {
			return 0, nil, err
		}
		if len(roles) > 0 && !slices.Contains(roles, u.Role) {
			return 0, nil, store.ErrForbidden
		}
		return h(r, u)
	})
}

func (s *Server) errorResponse(r *http.Request, err error) (int, any) {
	status, message := http.StatusInternalServerError, "something went wrong"
	var he httpError
	var conflict store.ConflictError
	switch {
	case errors.As(err, &he):
		status, message = he.status, he.message
	case errors.As(err, &conflict):
		status, message = http.StatusConflict, conflict.Error()
	case errors.Is(err, store.ErrNotFound):
		status, message = http.StatusNotFound, "not found"
	case errors.Is(err, store.ErrForbidden):
		status, message = http.StatusForbidden, err.Error()
	default:
		s.log.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	return status, map[string]string{"error": message}
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{w, http.StatusOK}
		ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
		defer cancel()
		defer func() {
			if p := recover(); p != nil {
				s.log.Error("panic", "value", p, "path", r.URL.Path)
				http.Error(rec, `{"error":"something went wrong"}`, http.StatusInternalServerError)
			}
			s.log.Info("request", "method", r.Method, "path", r.URL.Path, "status", rec.status, "took", time.Since(start))
		}()
		next.ServeHTTP(rec, r.WithContext(ctx))
	})
}

func (s *Server) health(r *http.Request) (int, any, error) {
	if err := s.store.Ping(r.Context()); err != nil {
		return 0, nil, httpError{http.StatusServiceUnavailable, "database unavailable"}
	}
	return http.StatusOK, map[string]string{"status": "ok"}, nil
}

func decode[T any](r *http.Request) (T, error) {
	var v T
	d := json.NewDecoder(r.Body)
	d.DisallowUnknownFields()
	if err := d.Decode(&v); err != nil {
		var tooBig *http.MaxBytesError
		if errors.As(err, &tooBig) {
			return v, httpError{http.StatusRequestEntityTooLarge, "request body is too large"}
		}
		return v, badRequest("invalid JSON body: %s", strings.TrimPrefix(err.Error(), "json: "))
	}
	if _, err := d.Token(); err != io.EOF {
		return v, badRequest("invalid JSON body: expected a single object")
	}
	return v, nil
}

func pathID(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, badRequest("the id in the path must be a positive number")
	}
	return id, nil
}

func queryInt(r *http.Request, name string, def, lo, hi int) (int, error) {
	raw := r.URL.Query().Get(name)
	if raw == "" {
		return def, nil
	}
	n, err := strconv.Atoi(raw)
	if err != nil || n < lo || n > hi {
		return 0, badRequest("%s must be a number from %d to %d", name, lo, hi)
	}
	return n, nil
}

func page(r *http.Request) (p store.Page, err error) {
	if p.Limit, err = queryInt(r, "limit", 20, 1, 100); err != nil {
		return p, err
	}
	p.Offset, err = queryInt(r, "offset", 0, 0, 1_000_000)
	return p, err
}

// text trims *v in place and checks its length in characters.
func text(field string, v *string, minLen, maxLen int) error {
	*v = strings.TrimSpace(*v)
	if n := len([]rune(*v)); n < minLen || n > maxLen {
		return badRequest("%s must be %d to %d characters", field, minLen, maxLen)
	}
	if strings.ContainsRune(*v, 0) { // PostgreSQL text cannot hold NUL
		return badRequest("%s contains an invalid character", field)
	}
	return nil
}

const maxCents = 10_000_000

func cents(field string, v *int64) error {
	if v != nil && (*v < 0 || *v > maxCents) {
		return badRequest("%s must be from 0 to %d", field, maxCents)
	}
	return nil
}
