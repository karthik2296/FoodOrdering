package store

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
)

const (
	StatusPlaced         = "placed"
	StatusAccepted       = "accepted"
	StatusPreparing      = "preparing"
	StatusReady          = "ready"
	StatusOutForDelivery = "out_for_delivery"
	StatusDelivered      = "delivered"
	StatusRejected       = "rejected"
	StatusCancelled      = "cancelled"
)

var Statuses = []string{StatusPlaced, StatusAccepted, StatusPreparing, StatusReady,
	StatusOutForDelivery, StatusDelivered, StatusRejected, StatusCancelled}

// Allowed status changes for each party to an order, as from -> to.
// ready -> out_for_delivery is absent because it happens through ClaimOrder.
var (
	customerMoves = map[string][]string{
		StatusPlaced:   {StatusCancelled},
		StatusAccepted: {StatusCancelled},
	}
	restaurantMoves = map[string][]string{
		StatusPlaced:    {StatusAccepted, StatusRejected},
		StatusAccepted:  {StatusPreparing, StatusCancelled},
		StatusPreparing: {StatusReady},
	}
	driverMoves = map[string][]string{StatusOutForDelivery: {StatusDelivered}}
	adminMoves  = map[string][]string{
		StatusPlaced:         {StatusAccepted, StatusRejected, StatusCancelled},
		StatusAccepted:       {StatusPreparing, StatusCancelled},
		StatusPreparing:      {StatusReady},
		StatusOutForDelivery: {StatusDelivered},
	}
)

type Order struct {
	ID               int64     `json:"id"`
	CustomerID       int64     `json:"customer_id"`
	CustomerName     string    `json:"customer_name"`
	RestaurantID     int64     `json:"restaurant_id"`
	RestaurantName   string    `json:"restaurant_name"`
	PickupAddress    string    `json:"pickup_address"`
	OwnerID          int64     `json:"-"`
	DriverID         *int64    `json:"driver_id"`
	Status           string    `json:"status"`
	DeliveryAddress  string    `json:"delivery_address"`
	Phone            string    `json:"phone"`
	Notes            string    `json:"notes"`
	SubtotalCents    int64     `json:"subtotal_cents"`
	DeliveryFeeCents int64     `json:"delivery_fee_cents"`
	TaxCents         int64     `json:"tax_cents"`
	TotalCents       int64     `json:"total_cents"`
	CreatedAt        time.Time `json:"created_at"`
	UpdatedAt        time.Time `json:"updated_at"`
}

type OrderItem struct {
	MenuItemID *int64 `json:"menu_item_id"` // null once the dish is deleted from the menu
	Name       string `json:"name"`
	PriceCents int64  `json:"price_cents"`
	Quantity   int    `json:"quantity"`
}

type OrderEvent struct {
	Status    string    `json:"status"`
	CreatedAt time.Time `json:"created_at"`
}

type OrderDetail struct {
	Order
	Items   []OrderItem  `json:"items"`
	History []OrderEvent `json:"history"`
}

const orderSelect = `SELECT o.id, o.customer_id, o.customer_name, o.restaurant_id, r.name AS restaurant_name,
	r.address AS pickup_address, r.owner_id, o.driver_id, o.status, o.delivery_address, o.phone, o.notes,
	o.subtotal_cents, o.delivery_fee_cents, o.tax_cents, o.total_cents, o.created_at, o.updated_at
	FROM orders o JOIN restaurants r ON r.id = o.restaurant_id `

type CheckoutInput struct {
	DeliveryAddress string `json:"delivery_address"`
	Phone           string `json:"phone"`
	Notes           string `json:"notes"`
	// ExpectedTotalCents, when sent, must match the total. It protects the
	// customer from a price that changed after they last saw the cart.
	ExpectedTotalCents *int64 `json:"expected_total_cents"`
	// IdempotencyKey, when set, makes a repeat of the request return the first order.
	IdempotencyKey string `json:"-"`
}

var ErrKeyReused = errors.New("that Idempotency-Key was already used for a different request")

// existingOrder finds the order already placed with this key, or returns 0.
func existingOrder(ctx context.Context, tx pgx.Tx, customerID int64, key string, hash []byte) (int64, error) {
	var id int64
	var oldHash []byte
	err := tx.QueryRow(ctx, `SELECT id, request_hash FROM orders WHERE customer_id = $1 AND idempotency_key = $2`,
		customerID, key).Scan(&id, &oldHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err == nil && !bytes.Equal(oldHash, hash) {
		err = ErrKeyReused
	}
	return id, err
}

// Checkout turns the user's cart into an order and empties the cart. It reports
// false if the idempotency key matched an order that was already placed.
func (s *Store) Checkout(ctx context.Context, u User, in CheckoutInput) (OrderDetail, bool, error) {
	body, err := json.Marshal(in)
	if err != nil {
		return OrderDetail{}, false, err
	}
	hash := sha256.Sum256(body)
	var id int64
	created := false
	err = s.tx(ctx, func(tx pgx.Tx) error {
		if err := lockCart(ctx, tx, u.ID); err != nil {
			return err
		}
		// The lock above means a simultaneous retry waits here until the first
		// request commits. This comes before the cart, opening and stock checks
		// because those may no longer pass once the order exists.
		if in.IdempotencyKey != "" {
			var err error
			if id, err = existingOrder(ctx, tx, u.ID, in.IdempotencyKey, hash[:]); err != nil || id != 0 {
				return err
			}
		}
		c, r, err := loadCart(ctx, tx, u.ID)
		if err != nil {
			return err
		}
		if len(c.Items) == 0 {
			return ConflictError("your cart is empty")
		}
		if err := orderable(c, r); err != nil {
			return err
		}
		if in.ExpectedTotalCents != nil && *in.ExpectedTotalCents != c.TotalCents {
			return ConflictError(fmt.Sprintf("the total is now %d cents; check your cart and try again", c.TotalCents))
		}
		if id, err = insertOrder(ctx, tx, u.ID, u.Name, c, in, hash[:]); err != nil {
			return err
		}
		if _, err = tx.Exec(ctx, `DELETE FROM cart_items WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		created = true
		return nil
	})
	if err != nil {
		return OrderDetail{}, false, err
	}
	o, err := s.Order(ctx, u, id)
	return o, created, err
}

// orderable reports why these dishes cannot be ordered right now, if they can't.
func orderable(c Cart, r Restaurant) error {
	if !r.IsOpen {
		return ConflictError("the restaurant is closed")
	}
	for _, it := range c.Items {
		if !it.IsAvailable {
			return ConflictError(fmt.Sprintf("%q is no longer available; remove it from the order", it.Name))
		}
	}
	if c.SubtotalCents < r.MinOrderCents {
		return ConflictError(fmt.Sprintf("the minimum order is %d cents before delivery", r.MinOrderCents))
	}
	return nil
}

// insertOrder saves a priced cart as a placed order and returns its id.
func insertOrder(ctx context.Context, tx pgx.Tx, customerID int64, name string, c Cart, in CheckoutInput, hash []byte) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, `INSERT INTO orders (customer_id, customer_name, restaurant_id, delivery_address, phone, notes,
		subtotal_cents, delivery_fee_cents, tax_cents, total_cents, idempotency_key, request_hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, NULLIF($11, ''), $12) RETURNING id`,
		customerID, name, c.RestaurantID, in.DeliveryAddress, in.Phone, in.Notes, c.SubtotalCents, c.DeliveryFeeCents,
		c.TaxCents, c.TotalCents, in.IdempotencyKey, hash).Scan(&id)
	if err != nil {
		return 0, err
	}
	for _, it := range c.Items {
		if _, err := tx.Exec(ctx, `INSERT INTO order_items (order_id, menu_item_id, name, price_cents, quantity)
			VALUES ($1, $2, $3, $4, $5)`, id, it.MenuItemID, it.Name, it.PriceCents, it.Quantity); err != nil {
			return 0, err
		}
	}
	return id, addEvent(ctx, tx, id, StatusPlaced, customerID)
}

func addEvent(ctx context.Context, tx pgx.Tx, orderID int64, status string, actorID int64) error {
	_, err := tx.Exec(ctx, `INSERT INTO order_events (order_id, status, actor_id) VALUES ($1, $2, $3)`,
		orderID, status, actorID)
	return err
}

func (o Order) visibleTo(u User) bool {
	return u.Role == RoleAdmin || o.CustomerID == u.ID || o.OwnerID == u.ID ||
		(o.DriverID != nil && *o.DriverID == u.ID)
}

// Order returns ErrNotFound for someone else's order, so ids reveal nothing.
func (s *Store) Order(ctx context.Context, u User, id int64) (OrderDetail, error) {
	o, err := one[Order](ctx, s.db, orderSelect+`WHERE o.id = $1`, id)
	if err == nil && !o.visibleTo(u) {
		err = ErrNotFound
	}
	if err != nil {
		return OrderDetail{}, err
	}
	d := OrderDetail{Order: o}
	if d.Items, err = many[OrderItem](ctx, s.db, `SELECT menu_item_id, name, price_cents, quantity
		FROM order_items WHERE order_id = $1 ORDER BY id`, id); err != nil {
		return OrderDetail{}, err
	}
	d.History, err = many[OrderEvent](ctx, s.db, `SELECT status, created_at
		FROM order_events WHERE order_id = $1 ORDER BY id`, id)
	return d, err
}

type OrderFilter struct {
	Status       string
	RestaurantID int64
	Page
}

// ListOrders returns, newest first, the orders the user placed, received or
// delivers. Admins see every order.
func (s *Store) ListOrders(ctx context.Context, u User, f OrderFilter) ([]Order, error) {
	return many[Order](ctx, s.db, orderSelect+`
		WHERE ($1 OR o.customer_id = $2 OR r.owner_id = $2 OR o.driver_id = $2)
		  AND ($3 = '' OR o.status = $3) AND ($4 = 0 OR o.restaurant_id = $4)
		ORDER BY o.id DESC LIMIT $5 OFFSET $6`,
		u.Role == RoleAdmin, u.ID, f.Status, f.RestaurantID, f.Limit, f.Offset)
}

// UpdateOrderStatus moves an order along if this user may make that change.
func (s *Store) UpdateOrderStatus(ctx context.Context, u User, id int64, to string) (OrderDetail, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		// The row lock makes competing changes, such as accept and cancel, take turns.
		o, err := one[Order](ctx, tx, orderSelect+`WHERE o.id = $1 FOR UPDATE OF o`, id)
		if err != nil {
			return err
		}
		if !o.visibleTo(u) {
			return ErrNotFound
		}
		allowed := (o.CustomerID == u.ID && slices.Contains(customerMoves[o.Status], to)) ||
			(o.OwnerID == u.ID && slices.Contains(restaurantMoves[o.Status], to)) ||
			(o.DriverID != nil && *o.DriverID == u.ID && slices.Contains(driverMoves[o.Status], to)) ||
			(u.Role == RoleAdmin && slices.Contains(adminMoves[o.Status], to))
		if !allowed {
			return ConflictError(fmt.Sprintf("you cannot change this order from %s to %s", o.Status, to))
		}
		if _, err = tx.Exec(ctx, `UPDATE orders SET status = $2, updated_at = now() WHERE id = $1`, id, to); err != nil {
			return err
		}
		return addEvent(ctx, tx, id, to, u.ID)
	})
	if err != nil {
		return OrderDetail{}, err
	}
	return s.Order(ctx, u, id)
}

// AvailableDeliveries lists orders waiting for a driver, oldest first.
func (s *Store) AvailableDeliveries(ctx context.Context, p Page) ([]Order, error) {
	return many[Order](ctx, s.db, orderSelect+`WHERE o.status = 'ready' ORDER BY o.id LIMIT $1 OFFSET $2`,
		p.Limit, p.Offset)
}

// ClaimOrder assigns a ready order to a driver. Only one driver can win.
func (s *Store) ClaimOrder(ctx context.Context, driver User, id int64) (OrderDetail, error) {
	err := s.tx(ctx, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `UPDATE orders SET status = 'out_for_delivery', driver_id = $2, updated_at = now()
			WHERE id = $1 AND status = 'ready'`, id, driver.ID)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return ConflictError("that order is not available for pickup")
		}
		return addEvent(ctx, tx, id, StatusOutForDelivery, driver.ID)
	})
	if err != nil {
		return OrderDetail{}, err
	}
	return s.Order(ctx, driver, id)
}
