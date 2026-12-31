package store

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	agentEmail    = "agent@agent.invalid" // created by migration 004
	quoteLifetime = time.Hour
)

type QuoteItem struct {
	MenuItemID int64 `json:"menu_item_id"`
	Quantity   int   `json:"quantity"`
}

type Quote struct {
	ID               string     `json:"quote_id"`
	RestaurantID     int64      `json:"restaurant_id"`
	RestaurantName   string     `json:"restaurant_name"`
	Items            []CartItem `json:"items"`
	SubtotalCents    int64      `json:"subtotal_cents"`
	DeliveryFeeCents int64      `json:"delivery_fee_cents"`
	TaxCents         int64      `json:"tax_cents"`
	TotalCents       int64      `json:"total_cents"`
	ExpiresAt        time.Time  `json:"expires_at"`
}

// priceItems is loadCart for dishes that are listed in the request.
func priceItems(ctx context.Context, tx pgx.Tx, restaurantID int64, ids []int64, quantities []int32) (Cart, Restaurant, error) {
	items, err := many[CartItem](ctx, tx, `SELECT m.id AS menu_item_id, m.name, m.price_cents, q.quantity, m.is_available
		FROM unnest($2::bigint[], $3::int[]) AS q (id, quantity) JOIN menu_items m ON m.id = q.id
		WHERE m.restaurant_id = $1 ORDER BY m.id FOR SHARE OF m`, restaurantID, ids, quantities)
	if err != nil {
		return Cart{}, Restaurant{}, err
	}
	r, err := one[Restaurant](ctx, tx, `SELECT `+restaurantCols+` FROM restaurants WHERE id = $1 FOR SHARE`, restaurantID)
	if errors.Is(err, ErrNotFound) {
		err = ConflictError(fmt.Sprintf("there is no restaurant %d", restaurantID))
	}
	if err != nil {
		return Cart{}, r, err
	}
	for _, id := range ids {
		if !slices.ContainsFunc(items, func(it CartItem) bool { return it.MenuItemID == id }) {
			return Cart{}, r, ConflictError(fmt.Sprintf("dish %d is not on the menu of %s", id, r.Name))
		}
	}
	return price(items, r), r, nil
}

// CreateQuote prices dishes for an agent to read out. It places no order.
func (s *Store) CreateQuote(ctx context.Context, restaurantID int64, in []QuoteItem) (Quote, error) {
	var q Quote
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `DELETE FROM quotes WHERE id IN
			(SELECT id FROM quotes WHERE expires_at <= now() LIMIT 100 FOR UPDATE SKIP LOCKED)`); err != nil {
			return err
		}
		var ids []int64
		var quantities []int32
		for _, it := range in {
			ids = append(ids, it.MenuItemID)
			quantities = append(quantities, int32(it.Quantity))
		}
		c, r, err := priceItems(ctx, tx, restaurantID, ids, quantities)
		if err != nil {
			return err
		}
		if err := orderable(c, r); err != nil {
			return err
		}
		q = Quote{rand.Text(), r.ID, r.Name, c.Items, c.SubtotalCents, c.DeliveryFeeCents, c.TaxCents, c.TotalCents,
			time.Now().Add(quoteLifetime).UTC().Truncate(time.Second)}
		_, err = tx.Exec(ctx, `INSERT INTO quotes VALUES ($1, $2, $3, $4, $5, $6)`,
			q.ID, r.ID, ids, quantities, c.TotalCents, q.ExpiresAt)
		return err
	})
	return q, err
}

type AgentOrderInput struct {
	QuoteID         string `json:"quote_id"`
	CustomerName    string `json:"customer_name"`
	Phone           string `json:"phone"`
	DeliveryAddress string `json:"delivery_address"`
	Notes           string `json:"notes"`
}

// PlaceQuote turns a quote into an order. Repeating it returns the same order
// and reports false.
func (s *Store) PlaceQuote(ctx context.Context, in AgentOrderInput) (OrderDetail, bool, error) {
	agent, err := s.UserByEmail(ctx, agentEmail)
	if err != nil {
		return OrderDetail{}, false, fmt.Errorf("agent account: %w", err)
	}
	body, err := json.Marshal(in)
	if err != nil {
		return OrderDetail{}, false, err
	}
	hash := sha256.Sum256(body)
	var id int64
	created := false
	err = s.tx(ctx, func(tx pgx.Tx) error {
		var restaurantID, total int64
		var ids []int64
		var quantities []int32
		var expired bool
		// The row lock makes simultaneous retries take turns.
		quoteErr := tx.QueryRow(ctx, `SELECT restaurant_id, menu_item_ids, quantities, total_cents, expires_at <= now()
			FROM quotes WHERE id = $1 FOR UPDATE`, in.QuoteID).Scan(&restaurantID, &ids, &quantities, &total, &expired)
		if quoteErr != nil && !errors.Is(quoteErr, pgx.ErrNoRows) {
			return quoteErr
		}
		// A retry must find its order even after the quote is gone.
		var err error
		if id, err = existingOrder(ctx, tx, agent.ID, in.QuoteID, hash[:]); err != nil || id != 0 {
			if errors.Is(err, ErrKeyReused) {
				err = ConflictError("that quote was already ordered with different details; ask for a new quote to order again")
			}
			return err
		}
		if quoteErr != nil || expired {
			return ConflictError("that quote does not exist or has expired; ask for a new one")
		}
		c, r, err := priceItems(ctx, tx, restaurantID, ids, quantities)
		if err != nil {
			return err
		}
		if err := orderable(c, r); err != nil {
			return err
		}
		if c.TotalCents != total {
			return ConflictError("prices changed since that quote; ask for a new one and confirm the total with the customer")
		}
		id, err = insertOrder(ctx, tx, agent.ID, in.CustomerName, c, CheckoutInput{DeliveryAddress: in.DeliveryAddress,
			Phone: in.Phone, Notes: in.Notes, IdempotencyKey: in.QuoteID}, hash[:])
		created = err == nil
		return err
	})
	if err != nil {
		return OrderDetail{}, false, err
	}
	o, err := s.Order(ctx, agent, id)
	return o, created, err
}

// AgentOrder finds an order placed by an agent, if phone is the one on it.
func (s *Store) AgentOrder(ctx context.Context, id int64, phone string) (OrderDetail, error) {
	agent, err := s.UserByEmail(ctx, agentEmail)
	if err != nil {
		return OrderDetail{}, fmt.Errorf("agent account: %w", err)
	}
	o, err := s.Order(ctx, agent, id)
	if err == nil && (o.CustomerID != agent.ID || Digits(o.Phone) != Digits(phone)) {
		err = ErrNotFound
	}
	if err != nil {
		return OrderDetail{}, err
	}
	return o, nil
}

// Digits drops everything but 0 to 9, so "(555) 010-0000" equals "5550100000".
func Digits(s string) string {
	return strings.Map(func(r rune) rune {
		if r < '0' || r > '9' {
			return -1
		}
		return r
	}, s)
}
