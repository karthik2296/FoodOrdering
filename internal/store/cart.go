package store

import (
	"context"

	"github.com/jackc/pgx/v5"
)

type CartItem struct {
	MenuItemID  int64  `json:"menu_item_id"`
	Name        string `json:"name"`
	PriceCents  int64  `json:"price_cents"`
	Quantity    int    `json:"quantity"`
	IsAvailable bool   `json:"is_available"`
}

type Cart struct {
	RestaurantID     *int64     `json:"restaurant_id"` // null when the cart is empty
	Items            []CartItem `json:"items"`
	SubtotalCents    int64      `json:"subtotal_cents"`
	DeliveryFeeCents int64      `json:"delivery_fee_cents"`
	TaxCents         int64      `json:"tax_cents"`
	TotalCents       int64      `json:"total_cents"`
}

func (s *Store) Cart(ctx context.Context, userID int64) (Cart, error) {
	var c Cart
	err := s.tx(ctx, func(tx pgx.Tx) (err error) {
		if err = lockCart(ctx, tx, userID); err == nil {
			c, _, err = loadCart(ctx, tx, userID)
		}
		return err
	})
	return c, err
}

// lockCart serialises changes to one user's cart, including checkout, so a
// double-tapped order button cannot create two orders.
func lockCart(ctx context.Context, tx pgx.Tx, userID int64) error {
	_, err := tx.Exec(ctx, `SELECT 1 FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID)
	return err
}

// loadCart reads the cart at current prices. The share locks hold those prices
// steady until the transaction ends.
func loadCart(ctx context.Context, tx pgx.Tx, userID int64) (Cart, Restaurant, error) {
	var r Restaurant
	items, err := many[CartItem](ctx, tx, `SELECT m.id AS menu_item_id, m.name, m.price_cents, c.quantity, m.is_available
		FROM cart_items c JOIN menu_items m ON m.id = c.menu_item_id
		WHERE c.user_id = $1 ORDER BY m.id FOR SHARE OF m`, userID)
	if err != nil || len(items) == 0 {
		return Cart{Items: []CartItem{}}, r, err
	}
	r, err = one[Restaurant](ctx, tx, `SELECT `+restaurantCols+` FROM restaurants
		WHERE id = (SELECT restaurant_id FROM menu_items WHERE id = $1) FOR SHARE`, items[0].MenuItemID)
	if err != nil {
		return Cart{}, r, err
	}
	return price(items, r), r, nil
}

func price(items []CartItem, r Restaurant) Cart {
	c := Cart{RestaurantID: &r.ID, Items: items, DeliveryFeeCents: r.DeliveryFeeCents}
	for _, it := range items {
		c.SubtotalCents += it.PriceCents * int64(it.Quantity)
	}
	c.TaxCents = tax(c.SubtotalCents, r.TaxRateBPS)
	c.TotalCents = c.SubtotalCents + c.DeliveryFeeCents + c.TaxCents
	return c
}

// tax applies to the food, not the delivery fee, and rounds half a cent up.
func tax(subtotalCents int64, rateBPS int) int64 {
	return (subtotalCents*int64(rateBPS) + 5000) / 10000
}

// SetCartItem sets the quantity of one dish. Repeating the call has no extra effect.
func (s *Store) SetCartItem(ctx context.Context, userID, menuItemID int64, quantity int) (Cart, error) {
	var c Cart
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if err := lockCart(ctx, tx, userID); err != nil {
			return err
		}
		m, err := one[MenuItem](ctx, tx, `SELECT `+menuCols+` FROM menu_items WHERE id = $1`, menuItemID)
		if err != nil {
			return err
		}
		if !m.IsAvailable {
			return ConflictError("that dish is not available right now")
		}
		var mixed bool
		err = tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM cart_items c JOIN menu_items m ON m.id = c.menu_item_id
			WHERE c.user_id = $1 AND m.restaurant_id <> $2)`, userID, m.RestaurantID).Scan(&mixed)
		if err != nil {
			return err
		}
		if mixed {
			return ConflictError("your cart has dishes from another restaurant; empty it first")
		}
		if _, err = tx.Exec(ctx, `INSERT INTO cart_items VALUES ($1, $2, $3)
			ON CONFLICT (user_id, menu_item_id) DO UPDATE SET quantity = EXCLUDED.quantity`,
			userID, menuItemID, quantity); err != nil {
			return err
		}
		c, _, err = loadCart(ctx, tx, userID)
		return err
	})
	return c, err
}

func (s *Store) RemoveCartItem(ctx context.Context, userID, menuItemID int64) (Cart, error) {
	var c Cart
	err := s.tx(ctx, func(tx pgx.Tx) error {
		if err := lockCart(ctx, tx, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM cart_items WHERE user_id = $1 AND menu_item_id = $2`, userID, menuItemID)
		if err != nil {
			return err
		}
		c, _, err = loadCart(ctx, tx, userID)
		return err
	})
	return c, err
}

func (s *Store) ClearCart(ctx context.Context, userID int64) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if err := lockCart(ctx, tx, userID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `DELETE FROM cart_items WHERE user_id = $1`, userID)
		return err
	})
}
