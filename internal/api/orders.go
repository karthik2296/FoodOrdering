package api

import (
	"math"
	"net/http"
	"slices"
	"strings"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

func (s *Server) getCart(r *http.Request, u store.User) (int, any, error) {
	c, err := s.store.Cart(r.Context(), u.ID)
	return http.StatusOK, c, err
}

func (s *Server) clearCart(r *http.Request, u store.User) (int, any, error) {
	return http.StatusNoContent, nil, s.store.ClearCart(r.Context(), u.ID)
}

func (s *Server) setCartItem(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decode[struct {
		Quantity int `json:"quantity"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	if in.Quantity < 1 || in.Quantity > 99 {
		return 0, nil, badRequest("quantity must be from 1 to 99")
	}
	c, err := s.store.SetCartItem(r.Context(), u.ID, id, in.Quantity)
	return http.StatusOK, c, err
}

func (s *Server) removeCartItem(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	c, err := s.store.RemoveCartItem(r.Context(), u.ID, id)
	return http.StatusOK, c, err
}

func (s *Server) checkout(r *http.Request, u store.User) (int, any, error) {
	in, err := decode[store.CheckoutInput](r)
	if err != nil {
		return 0, nil, err
	}
	if err = firstError(
		text("delivery_address", &in.DeliveryAddress, 5, 300),
		text("phone", &in.Phone, 5, 30),
		text("notes", &in.Notes, 0, 500),
	); err != nil {
		return 0, nil, err
	}
	in.IdempotencyKey = r.Header.Get("Idempotency-Key")
	if err = text("Idempotency-Key", &in.IdempotencyKey, 0, 200); err != nil {
		return 0, nil, err
	}
	o, created, err := s.store.Checkout(r.Context(), u, in)
	if !created {
		return http.StatusOK, o, err // a retry of an order already placed
	}
	return http.StatusCreated, o, err
}

func checkStatus(status string) error {
	if !slices.Contains(store.Statuses, status) {
		return badRequest("status must be one of %s", strings.Join(store.Statuses, ", "))
	}
	return nil
}

func (s *Server) listOrders(r *http.Request, u store.User) (int, any, error) {
	p, err := page(r)
	if err != nil {
		return 0, nil, err
	}
	f := store.OrderFilter{Status: r.URL.Query().Get("status"), Page: p}
	if f.Status != "" {
		if err = checkStatus(f.Status); err != nil {
			return 0, nil, err
		}
	}
	restaurantID, err := queryInt(r, "restaurant_id", 0, 1, math.MaxInt)
	if err != nil {
		return 0, nil, err
	}
	f.RestaurantID = int64(restaurantID)
	list, err := s.store.ListOrders(r.Context(), u, f)
	return http.StatusOK, list, err
}

func (s *Server) getOrder(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.store.Order(r.Context(), u, id)
	return http.StatusOK, o, err
}

func (s *Server) updateOrderStatus(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decode[struct {
		Status string `json:"status"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	if err = checkStatus(in.Status); err != nil {
		return 0, nil, err
	}
	o, err := s.store.UpdateOrderStatus(r.Context(), u, id, in.Status)
	return http.StatusOK, o, err
}

func (s *Server) availableDeliveries(r *http.Request, _ store.User) (int, any, error) {
	p, err := page(r)
	if err != nil {
		return 0, nil, err
	}
	list, err := s.store.AvailableDeliveries(r.Context(), p)
	return http.StatusOK, list, err
}

func (s *Server) claimDelivery(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.store.ClaimOrder(r.Context(), u, id)
	return http.StatusOK, o, err
}
