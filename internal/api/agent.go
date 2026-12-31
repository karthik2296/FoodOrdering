package api

import (
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"net/http"
	"time"

	"github.com/karthik2296/FoodOrdering/internal/store"
)

// These endpoints let an AI agent order for customers who have no account. The
// agent's key opens nothing else in the API.

//go:embed openapi.json
var openAPI []byte

func (s *Server) agent(h handler) http.HandlerFunc {
	want := sha256.Sum256([]byte(s.opts.AgentKey))
	return s.wrap(func(r *http.Request) (int, any, error) {
		got := sha256.Sum256([]byte(r.Header.Get("X-API-Key")))
		if subtle.ConstantTimeCompare(got[:], want[:]) != 1 {
			return 0, nil, httpError{http.StatusUnauthorized, "unauthorized", "send the agent key in the X-API-Key header"}
		}
		return h(r)
	})
}

// agentOpenAPI describes the agent's tools, with this server's own address
// filled in because most agent builders need it.
func (s *Server) agentOpenAPI(r *http.Request) (int, any, error) {
	var doc map[string]any
	if err := json.Unmarshal(openAPI, &doc); err != nil {
		return 0, nil, err
	}
	scheme := "http"
	if s.opts.BehindProxy {
		scheme = "https"
	}
	doc["servers"] = []map[string]string{{"url": scheme + "://" + r.Host}}
	return http.StatusOK, doc, nil
}

func (s *Server) agentQuote(r *http.Request) (int, any, error) {
	in, err := decode[struct {
		RestaurantID int64             `json:"restaurant_id"`
		Items        []store.QuoteItem `json:"items"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	if len(in.Items) < 1 || len(in.Items) > 50 {
		return 0, nil, badRequest("items must list 1 to 50 dishes")
	}
	seen := map[int64]bool{}
	for _, it := range in.Items {
		if it.Quantity < 1 || it.Quantity > 99 {
			return 0, nil, badRequest("quantity must be from 1 to 99")
		}
		if seen[it.MenuItemID] {
			return 0, nil, badRequest("dish %d is listed twice; send it once with the full quantity", it.MenuItemID)
		}
		seen[it.MenuItemID] = true
	}
	q, err := s.store.CreateQuote(r.Context(), in.RestaurantID, in.Items)
	return http.StatusCreated, q, err
}

// agentOrder is an order without the internal ids an agent might read out.
type agentOrder struct {
	OrderID         int64             `json:"order_id"`
	Status          string            `json:"status"`
	RestaurantName  string            `json:"restaurant_name"`
	CustomerName    string            `json:"customer_name"`
	DeliveryAddress string            `json:"delivery_address"`
	Items           []store.OrderItem `json:"items"`
	TotalCents      int64             `json:"total_cents"`
	CreatedAt       time.Time         `json:"created_at"`
	UpdatedAt       time.Time         `json:"updated_at"`
}

func newAgentOrder(o store.OrderDetail) agentOrder {
	return agentOrder{o.ID, o.Status, o.RestaurantName, o.CustomerName, o.DeliveryAddress, o.Items, o.TotalCents,
		o.CreatedAt, o.UpdatedAt}
}

func (s *Server) agentPlaceOrder(r *http.Request) (int, any, error) {
	in, err := decode[store.AgentOrderInput](r)
	if err != nil {
		return 0, nil, err
	}
	if err = firstError(
		text("quote_id", &in.QuoteID, 1, 100),
		text("customer_name", &in.CustomerName, 1, 100),
		text("phone", &in.Phone, 5, 30),
		text("delivery_address", &in.DeliveryAddress, 5, 300),
		text("notes", &in.Notes, 0, 500),
	); err != nil {
		return 0, nil, err
	}
	if len(store.Digits(in.Phone)) < 5 { // the phone number is what later proves who is asking
		return 0, nil, badRequest("phone must have at least 5 digits")
	}
	o, created, err := s.store.PlaceQuote(r.Context(), in)
	if err != nil {
		return 0, nil, err
	}
	if !created {
		return http.StatusOK, newAgentOrder(o), nil // a retry of an order already placed
	}
	return http.StatusCreated, newAgentOrder(o), nil
}

// agentLookupOrder is a POST so that phone numbers stay out of URLs and logs.
func (s *Server) agentLookupOrder(r *http.Request) (int, any, error) {
	in, err := decode[struct {
		OrderID int64  `json:"order_id"`
		Phone   string `json:"phone"`
	}](r)
	if err != nil {
		return 0, nil, err
	}
	o, err := s.store.AgentOrder(r.Context(), in.OrderID, in.Phone)
	if err != nil {
		return 0, nil, err
	}
	return http.StatusOK, newAgentOrder(o), nil
}
