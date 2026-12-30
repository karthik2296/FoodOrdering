package store

import (
	"context"
	"time"
)

type Page struct{ Limit, Offset int }

type Restaurant struct {
	ID               int64     `json:"id"`
	OwnerID          int64     `json:"owner_id"`
	Name             string    `json:"name"`
	Cuisine          string    `json:"cuisine"`
	Address          string    `json:"address"`
	DeliveryFeeCents int64     `json:"delivery_fee_cents"`
	MinOrderCents    int64     `json:"min_order_cents"`
	TaxRateBPS       int       `json:"tax_rate_bps"` // basis points: 825 is 8.25%
	IsOpen           bool      `json:"is_open"`
	CreatedAt        time.Time `json:"created_at"`
}

// RestaurantInput is used to create and to patch. Nil fields keep their value.
type RestaurantInput struct {
	Name             *string `json:"name"`
	Cuisine          *string `json:"cuisine"`
	Address          *string `json:"address"`
	DeliveryFeeCents *int64  `json:"delivery_fee_cents"`
	MinOrderCents    *int64  `json:"min_order_cents"`
	TaxRateBPS       *int    `json:"tax_rate_bps"`
	IsOpen           *bool   `json:"is_open"`
}

type MenuItem struct {
	ID           int64  `json:"id"`
	RestaurantID int64  `json:"restaurant_id"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Category     string `json:"category"`
	PriceCents   int64  `json:"price_cents"`
	IsAvailable  bool   `json:"is_available"`
}

type MenuItemInput struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Category    *string `json:"category"`
	PriceCents  *int64  `json:"price_cents"`
	IsAvailable *bool   `json:"is_available"`
}

const (
	restaurantCols = `id, owner_id, name, cuisine, address, delivery_fee_cents, min_order_cents, tax_rate_bps, is_open, created_at`
	menuCols       = `id, restaurant_id, name, description, category, price_cents, is_available`
)

type RestaurantFilter struct {
	Search   string // matches the restaurant name or a dish on its menu
	Cuisine  string
	OpenOnly bool
	Page
}

func (s *Store) ListRestaurants(ctx context.Context, f RestaurantFilter) ([]Restaurant, error) {
	return many[Restaurant](ctx, s.db, `SELECT `+restaurantCols+` FROM restaurants r
		WHERE ($1 = '' OR strpos(lower(r.name), lower($1)) > 0 OR EXISTS (
		        SELECT 1 FROM menu_items m WHERE m.restaurant_id = r.id AND strpos(lower(m.name), lower($1)) > 0))
		  AND ($2 = '' OR lower(r.cuisine) = lower($2))
		  AND (NOT $3 OR r.is_open)
		ORDER BY r.id LIMIT $4 OFFSET $5`, f.Search, f.Cuisine, f.OpenOnly, f.Limit, f.Offset)
}

func (s *Store) Restaurant(ctx context.Context, id int64) (Restaurant, error) {
	return one[Restaurant](ctx, s.db, `SELECT `+restaurantCols+` FROM restaurants WHERE id = $1`, id)
}

func (s *Store) CreateRestaurant(ctx context.Context, ownerID int64, in RestaurantInput) (Restaurant, error) {
	return one[Restaurant](ctx, s.db, `INSERT INTO restaurants
		(owner_id, name, cuisine, address, delivery_fee_cents, min_order_cents, tax_rate_bps, is_open)
		VALUES ($1, $2, $3, $4, COALESCE($5, 0), COALESCE($6, 0), COALESCE($7, 0), COALESCE($8, false))
		RETURNING `+restaurantCols,
		ownerID, in.Name, in.Cuisine, in.Address, in.DeliveryFeeCents, in.MinOrderCents, in.TaxRateBPS, in.IsOpen)
}

// canManage reports ErrForbidden unless u owns the restaurant or is an admin.
func (s *Store) canManage(ctx context.Context, u User, restaurantID int64) error {
	r, err := s.Restaurant(ctx, restaurantID)
	if err != nil {
		return err
	}
	if r.OwnerID != u.ID && u.Role != RoleAdmin {
		return ErrForbidden
	}
	return nil
}

func (s *Store) UpdateRestaurant(ctx context.Context, u User, id int64, in RestaurantInput) (Restaurant, error) {
	if err := s.canManage(ctx, u, id); err != nil {
		return Restaurant{}, err
	}
	return one[Restaurant](ctx, s.db, `UPDATE restaurants SET
		name = COALESCE($2, name), cuisine = COALESCE($3, cuisine), address = COALESCE($4, address),
		delivery_fee_cents = COALESCE($5, delivery_fee_cents), min_order_cents = COALESCE($6, min_order_cents),
		tax_rate_bps = COALESCE($7, tax_rate_bps), is_open = COALESCE($8, is_open)
		WHERE id = $1 RETURNING `+restaurantCols,
		id, in.Name, in.Cuisine, in.Address, in.DeliveryFeeCents, in.MinOrderCents, in.TaxRateBPS, in.IsOpen)
}

func (s *Store) Menu(ctx context.Context, restaurantID int64) ([]MenuItem, error) {
	if _, err := s.Restaurant(ctx, restaurantID); err != nil {
		return nil, err
	}
	return many[MenuItem](ctx, s.db, `SELECT `+menuCols+` FROM menu_items
		WHERE restaurant_id = $1 ORDER BY category, name, id`, restaurantID)
}

func (s *Store) CreateMenuItem(ctx context.Context, u User, restaurantID int64, in MenuItemInput) (MenuItem, error) {
	if err := s.canManage(ctx, u, restaurantID); err != nil {
		return MenuItem{}, err
	}
	return one[MenuItem](ctx, s.db, `INSERT INTO menu_items
		(restaurant_id, name, description, category, price_cents, is_available)
		VALUES ($1, $2, COALESCE($3, ''), COALESCE($4, ''), $5, COALESCE($6, true)) RETURNING `+menuCols,
		restaurantID, in.Name, in.Description, in.Category, in.PriceCents, in.IsAvailable)
}

func (s *Store) menuItemForEdit(ctx context.Context, u User, id int64) error {
	m, err := one[MenuItem](ctx, s.db, `SELECT `+menuCols+` FROM menu_items WHERE id = $1`, id)
	if err != nil {
		return err
	}
	return s.canManage(ctx, u, m.RestaurantID)
}

func (s *Store) UpdateMenuItem(ctx context.Context, u User, id int64, in MenuItemInput) (MenuItem, error) {
	if err := s.menuItemForEdit(ctx, u, id); err != nil {
		return MenuItem{}, err
	}
	return one[MenuItem](ctx, s.db, `UPDATE menu_items SET
		name = COALESCE($2, name), description = COALESCE($3, description), category = COALESCE($4, category),
		price_cents = COALESCE($5, price_cents), is_available = COALESCE($6, is_available)
		WHERE id = $1 RETURNING `+menuCols,
		id, in.Name, in.Description, in.Category, in.PriceCents, in.IsAvailable)
}

func (s *Store) DeleteMenuItem(ctx context.Context, u User, id int64) error {
	if err := s.menuItemForEdit(ctx, u, id); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM menu_items WHERE id = $1`, id)
	return err
}
