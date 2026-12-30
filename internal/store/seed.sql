-- Sample data. The owner's password hash matches no password, so nobody can
-- sign in as them; an admin can manage these restaurants.
WITH owner AS (
    INSERT INTO users (email, name, password_hash, role)
    VALUES ('sample-owner@example.com', 'Sample Owner', '', 'owner')
    ON CONFLICT (email) DO NOTHING
    RETURNING id
), r AS (
    INSERT INTO restaurants (owner_id, name, cuisine, address, delivery_fee_cents, min_order_cents, tax_rate_bps, is_open)
    SELECT owner.id, v.name, v.cuisine, v.address, v.fee, v.min_order, 825, true
    FROM owner, (VALUES
        ('Dosa House', 'Indian', '1 Main St', 300, 1000),
        ('Luigi''s Pizza', 'Italian', '2 Main St', 250, 1200)
    ) AS v (name, cuisine, address, fee, min_order)
    RETURNING id, name
)
INSERT INTO menu_items (restaurant_id, name, description, category, price_cents)
SELECT r.id, v.name, v.description, v.category, v.price
FROM r JOIN (VALUES
    ('Dosa House', 'Masala Dosa', 'Crisp rice crepe with spiced potato', 'Mains', 1099),
    ('Dosa House', 'Idli Sambar', 'Steamed rice cakes with lentil stew', 'Mains', 799),
    ('Dosa House', 'Masala Chai', 'Spiced milk tea', 'Drinks', 299),
    ('Luigi''s Pizza', 'Margherita', 'Tomato, mozzarella and basil', 'Pizza', 1299),
    ('Luigi''s Pizza', 'Garlic Bread', 'With herb butter', 'Sides', 499)
) AS v (restaurant, name, description, category, price) ON v.restaurant = r.name;
