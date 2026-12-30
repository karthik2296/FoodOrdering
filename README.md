# FoodOrdering

A backend API for food ordering, written in Go with PostgreSQL. Restaurants publish menus, customers fill a cart and place orders, and drivers deliver them.

## Run it

With Docker:

```sh
cp .env.example .env   # then set JWT_SECRET, ADMIN_EMAIL and ADMIN_PASSWORD
docker compose up --build
curl localhost:8080/healthz
```

Without Docker, you need Go 1.27 and a PostgreSQL database. Tables are created at startup.

```sh
export DATABASE_URL='postgres://food:food@localhost:5432/food'
export JWT_SECRET="$(openssl rand -hex 32)"
export ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD=choose-a-password
go run ./cmd/api
```

| Variable | Meaning |
| --- | --- |
| `DATABASE_URL` | PostgreSQL connection string. Required. |
| `JWT_SECRET` | Signs login tokens. Required, at least 32 characters. |
| `ADMIN_EMAIL`, `ADMIN_PASSWORD` | Creates the first admin if that email is not registered. Optional. |
| `PORT` | Defaults to `8080`. |

## Try it

```sh
API=localhost:8080/v1
curl $API/auth/register -d '{"email":"owner@example.com","name":"Owner","password":"password1","role":"owner"}'
OWNER=...   # the token from the response

curl $API/restaurants -H "Authorization: Bearer $OWNER" \
  -d '{"name":"Dosa House","cuisine":"Indian","address":"1 Main St","delivery_fee_cents":300,"is_open":true}'
curl $API/restaurants/1/menu -H "Authorization: Bearer $OWNER" -d '{"name":"Masala Dosa","price_cents":1000}'

curl $API/auth/register -d '{"email":"me@example.com","name":"Me","password":"password1"}'
ME=...
curl -X PUT $API/cart/items/1 -H "Authorization: Bearer $ME" -d '{"quantity":2}'
curl $API/orders -H "Authorization: Bearer $ME" -d '{"delivery_address":"22 Oak Avenue","phone":"555-0100"}'
```

## Endpoints

Send the token as `Authorization: Bearer <token>`. Tokens last 24 hours. Errors look like `{"error": "message"}`. Lists accept `limit` (up to 100) and `offset`.

| Method and path | Who | What |
| --- | --- | --- |
| `GET /healthz` | anyone | Checks the API and database |
| `POST /v1/auth/register` | anyone | `email`, `name`, `password`, `role` (`customer` or `owner`) |
| `POST /v1/auth/login` | anyone | `email`, `password` |
| `GET /v1/me` | signed in | Your account |
| `GET /v1/restaurants` | anyone | Filters: `q` (restaurant or dish name), `cuisine`, `open=true` |
| `GET /v1/restaurants/{id}` | anyone | One restaurant |
| `GET /v1/restaurants/{id}/menu` | anyone | Its dishes |
| `POST /v1/restaurants` | owner, admin | `name`, `cuisine`, `address`, `delivery_fee_cents`, `min_order_cents`, `is_open` |
| `PATCH /v1/restaurants/{id}` | its owner, admin | Any of the same fields |
| `POST /v1/restaurants/{id}/menu` | its owner, admin | `name`, `price_cents`, `description`, `category`, `is_available` |
| `PATCH`, `DELETE /v1/menu-items/{id}` | its owner, admin | Edit or remove a dish |
| `GET`, `DELETE /v1/cart` | signed in | See or empty your cart |
| `PUT /v1/cart/items/{menu item id}` | signed in | Set `quantity` (1 to 99) |
| `DELETE /v1/cart/items/{menu item id}` | signed in | Remove a dish |
| `POST /v1/orders` | signed in | Order the cart: `delivery_address`, `phone`, `notes`, `expected_total_cents` |
| `GET /v1/orders` | signed in | Orders you placed, received or deliver. Filters: `status`, `restaurant_id` |
| `GET /v1/orders/{id}` | people on the order, admin | Items and status history |
| `POST /v1/orders/{id}/status` | people on the order, admin | `status`, following the rules below |
| `GET /v1/deliveries/available` | driver, admin | Orders waiting for a driver |
| `POST /v1/deliveries/{order id}/claim` | driver | Take an order |
| `GET /v1/admin/users` | admin | All accounts |
| `PATCH /v1/admin/users/{id}` | admin | Set `role`. This is how someone becomes a driver |

## Order status

```
placed -> accepted -> preparing -> ready -> out_for_delivery -> delivered
```

- The restaurant accepts or rejects a placed order, then marks it `preparing` and `ready`.
- A driver claims a ready order, which makes it `out_for_delivery`, then marks it `delivered`.
- The customer can cancel only while the order is `placed`. An admin can cancel until it is delivered.

## Rules worth knowing

- Money is a whole number of the smallest currency unit (cents, paise).
- A cart holds dishes from one restaurant at a time.
- An order keeps the dish names and prices from the moment it was placed.
- Send `expected_total_cents` at checkout to be refused, not charged more, if a price changed.

## Not included yet

Online payment (orders are pay on delivery), password reset and email verification, live push updates, reviews, images, and rate limiting. Put a rate limit in front of the login endpoint before making this public.

## Test

The tests empty the database they are given, so use a separate one.

```sh
createdb food_test
TEST_DATABASE_URL='postgres://food:food@localhost:5432/food_test' go test -race ./...
```

Without `TEST_DATABASE_URL` the tests are skipped.
