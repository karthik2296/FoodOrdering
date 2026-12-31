package api

import (
	"net/http"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

func (s *Server) listRestaurants(r *http.Request) (int, any, error) {
	p, err := page(r)
	if err != nil {
		return 0, nil, err
	}
	q := r.URL.Query()
	f := store.RestaurantFilter{Search: q.Get("q"), Cuisine: q.Get("cuisine"), OpenOnly: q.Get("open") == "true", Page: p}
	if err = text("q", &f.Search, 0, 100); err != nil {
		return 0, nil, err
	}
	if err = text("cuisine", &f.Cuisine, 0, 100); err != nil {
		return 0, nil, err
	}
	list, err := s.store.ListRestaurants(r.Context(), f)
	return http.StatusOK, list, err
}

func (s *Server) getRestaurant(r *http.Request) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.Restaurant(r.Context(), id)
	return http.StatusOK, v, err
}

func (s *Server) getMenu(r *http.Request) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.Menu(r.Context(), id)
	return http.StatusOK, v, err
}

// optional checks a text field that may be left out, unless it is required.
func optional(field string, v *string, required bool, minLen, maxLen int) error {
	if v == nil {
		if required {
			return badRequest("%s is required", field)
		}
		return nil
	}
	return text(field, v, minLen, maxLen)
}

func firstError(errs ...error) error {
	for _, err := range errs {
		if err != nil {
			return err
		}
	}
	return nil
}

func taxRate(bps *int) error {
	if bps != nil && (*bps < 0 || *bps > 10_000) {
		return badRequest("tax_rate_bps must be from 0 to 10000, where 825 means 8.25%%")
	}
	return nil
}

func decodeRestaurant(r *http.Request, create bool) (store.RestaurantInput, error) {
	in, err := decode[store.RestaurantInput](r)
	if err != nil {
		return in, err
	}
	return in, firstError(
		optional("name", in.Name, create, 1, 100),
		optional("cuisine", in.Cuisine, create, 1, 100),
		optional("address", in.Address, create, 1, 300),
		taxRate(in.TaxRateBPS),
		cents("delivery_fee_cents", in.DeliveryFeeCents),
		cents("min_order_cents", in.MinOrderCents),
	)
}

func decodeMenuItem(r *http.Request, create bool) (store.MenuItemInput, error) {
	in, err := decode[store.MenuItemInput](r)
	if err != nil {
		return in, err
	}
	if create && in.PriceCents == nil {
		return in, badRequest("price_cents is required")
	}
	return in, firstError(
		optional("name", in.Name, create, 1, 100),
		optional("description", in.Description, false, 0, 1000),
		optional("category", in.Category, false, 0, 100),
		cents("price_cents", in.PriceCents),
	)
}

func (s *Server) createRestaurant(r *http.Request, u store.User) (int, any, error) {
	in, err := decodeRestaurant(r, true)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.CreateRestaurant(r.Context(), u.ID, in)
	return http.StatusCreated, v, err
}

func (s *Server) updateRestaurant(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decodeRestaurant(r, false)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.UpdateRestaurant(r.Context(), u, id, in)
	return http.StatusOK, v, err
}

func (s *Server) createMenuItem(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decodeMenuItem(r, true)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.CreateMenuItem(r.Context(), u, id, in)
	return http.StatusCreated, v, err
}

func (s *Server) updateMenuItem(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	in, err := decodeMenuItem(r, false)
	if err != nil {
		return 0, nil, err
	}
	v, err := s.store.UpdateMenuItem(r.Context(), u, id, in)
	return http.StatusOK, v, err
}

func (s *Server) deleteMenuItem(r *http.Request, u store.User) (int, any, error) {
	id, err := pathID(r)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusNoContent, nil, s.store.DeleteMenuItem(r.Context(), u, id)
}
