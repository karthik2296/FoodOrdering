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

-- FAQs that describe how this API works. Only added when there are none.
INSERT INTO faqs (question, answer, keywords)
SELECT * FROM (VALUES
    ('Where is my order?',
     'Open the order to see its current status and history: placed, accepted, preparing, ready, out for delivery, then delivered.',
     'track tracking status late delay delayed waiting arrive arrived long'),
    ('How do I cancel my order?',
     'You can cancel an order until the restaurant starts preparing it. After that it can no longer be cancelled.',
     'cancellation stop undo mistake'),
    ('How can I pay?',
     'You pay on delivery. Online payment is not available yet.',
     'payment cash card online'),
    ('Is there a delivery fee or a minimum order?',
     'Each restaurant sets its own delivery fee and minimum order. Both are shown with the restaurant''s details.',
     'charge cost price shipping smallest'),
    ('Can I order from more than one restaurant?',
     'A cart holds dishes from one restaurant at a time. Place a separate order for each restaurant.',
     'two multiple several different cart mix combine'),
    ('Can I change my order after placing it?',
     'Orders can''t be edited. Cancel it before the restaurant starts preparing it, then place a new one.',
     'edit modify update add remove item address wrong'),
    ('Why can''t I check out?',
     'Checkout is refused when the cart is empty, the restaurant is closed, a dish is sold out, or the cart is below the restaurant''s minimum order.',
     'checkout place closed unavailable sold error fail refused')
) AS v (question, answer, keywords)
WHERE NOT EXISTS (SELECT 1 FROM faqs);
