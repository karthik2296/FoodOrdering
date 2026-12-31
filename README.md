# FoodOrdering

A backend API for food ordering, written in Go with PostgreSQL. Restaurants publish menus, customers fill a cart and place orders, and drivers deliver them.

## Run it

With Docker:

```sh
cp .env.example .env   # then set ADMIN_EMAIL and ADMIN_PASSWORD
docker compose up --build
curl localhost:8080/health
```

Without Docker, you need Go 1.27 and a PostgreSQL database. Tables are created at startup.

```sh
export DATABASE_URL='postgres://food:food@localhost:5432/food'
export ADMIN_EMAIL=admin@example.com ADMIN_PASSWORD=choose-a-password
go run ./cmd/api
```

| Variable | Meaning |
| --- | --- |
| `DATABASE_URL` | PostgreSQL connection string. Required. |
| `ADMIN_EMAIL`, `ADMIN_PASSWORD` | Creates the first admin if that email is not registered. Optional. |
| `AGENT_API_KEY` | Turns on the endpoints for an AI agent. At least 32 characters. Optional. |
| `PORT` | Defaults to `8080`. |

Two more commands use the same `DATABASE_URL`:

```sh
go run ./cmd/api seed   # adds two sample restaurants and starter FAQs, once
USER_PASSWORD=password1 go run ./cmd/api create-user -role owner -email owner@example.com -name Owner
```

`create-user` also makes `driver` and `admin` accounts. With Docker, use `docker compose run --rm api seed`, or `docker compose run --rm -e USER_PASSWORD=... api create-user ...`.

To run it on Google Cloud and connect an agent built in CX Agent Studio, follow [deploy/README.md](deploy/README.md).

## Try it

This uses the owner account created above.

```sh
API=localhost:8080/v1
curl $API/auth/login -d '{"email":"owner@example.com","password":"password1"}'
OWNER=...   # the token from the response

curl $API/restaurants -H "Authorization: Bearer $OWNER" \
  -d '{"name":"Dosa House","cuisine":"Indian","address":"1 Main St","delivery_fee_cents":300,"tax_rate_bps":825,"is_open":true}'
curl $API/restaurants/1/menu -H "Authorization: Bearer $OWNER" -d '{"name":"Masala Dosa","price_cents":1000}'

curl $API/auth/register -d '{"email":"me@example.com","name":"Me","password":"password1"}'
ME=...
curl -X PUT $API/cart/items/1 -H "Authorization: Bearer $ME" -d '{"quantity":2}'
curl $API/orders -H "Authorization: Bearer $ME" -H "Idempotency-Key: $(uuidgen)" \
  -d '{"delivery_address":"22 Oak Avenue","phone":"555-0100"}'
```

## Endpoints

Send the token as `Authorization: Bearer <token>`. Tokens last 24 hours. Errors look like `{"error":{"code":"not_found","message":"not found"}}`; programs should check `code`. Lists accept `limit` (up to 100) and `offset`.

| Method and path | Who | What |
| --- | --- | --- |
| `GET /healthz` | anyone | Checks the API and database |
| `POST /v1/auth/register` | anyone | `email`, `name`, `password`. Always creates a customer |
| `POST /v1/auth/login` | anyone | `email`, `password` |
| `POST /v1/auth/logout` | signed in | Ends the token that was sent |
| `GET /v1/me` | signed in | Your account |
| `GET /v1/restaurants` | anyone | Filters: `q` (restaurant or dish name), `cuisine`, `open=true` |
| `GET /v1/restaurants/{id}` | anyone | One restaurant |
| `GET /v1/restaurants/{id}/menu` | anyone | Its dishes |
| `POST /v1/restaurants` | owner, admin | `name`, `cuisine`, `address`, `delivery_fee_cents`, `min_order_cents`, `tax_rate_bps`, `is_open` |
| `PATCH /v1/restaurants/{id}` | its owner, admin | Any of the same fields |
| `POST /v1/restaurants/{id}/menu` | its owner, admin | `name`, `price_cents`, `description`, `category`, `is_available` |
| `PATCH`, `DELETE /v1/menu-items/{id}` | its owner, admin | Edit or remove a dish |
| `GET`, `DELETE /v1/cart` | customer | See or empty your cart |
| `PUT /v1/cart/items/{menu item id}` | customer | Set `quantity` (1 to 99) |
| `DELETE /v1/cart/items/{menu item id}` | customer | Remove a dish |
| `POST /v1/orders` | customer | Order the cart: `delivery_address`, `phone`, `notes`, `expected_total_cents`. Optional `Idempotency-Key` header |
| `GET /v1/orders` | signed in | Orders you placed, received or deliver. Filters: `status`, `restaurant_id` |
| `GET /v1/orders/{id}` | people on the order, admin | Items and status history |
| `PATCH /v1/orders/{id}/status` | people on the order, admin | `status`, following the rules below |
| `GET /v1/deliveries/available` | driver, admin | Orders waiting for a driver |
| `POST /v1/deliveries/{order id}/claim` | driver | Take an order |
| `GET /v1/faqs` | anyone | Saved questions and answers |
| `POST /v1/faqs/ask` | anyone | Send a `question` in the customer's own words, get the closest saved answer |
| `POST /v1/faqs` | admin | `question`, `answer`, `keywords` |
| `PATCH`, `DELETE /v1/faqs/{id}` | admin | Edit or remove an FAQ |
| `GET /v1/agent/openapi.json` | anyone | Describes the agent's tools, for agent builders |
| `POST /v1/agent/quotes` | agent key | `restaurant_id`, `items` (`menu_item_id`, `quantity`). Prices them, places nothing |
| `POST /v1/agent/orders` | agent key | `quote_id`, `customer_name`, `phone`, `delivery_address`, `notes` |
| `POST /v1/agent/orders/lookup` | agent key | `order_id`, `phone`. The phone must match the order |
| `GET /v1/admin/users` | admin | All accounts |
| `PATCH /v1/admin/users/{id}` | admin | Set `role`. For example, to make someone a driver or owner |

## Order status

```
placed -> accepted -> preparing -> ready -> out_for_delivery -> delivered
```

- The restaurant accepts or rejects a placed order, then marks it `preparing` and `ready`.
- A driver claims a ready order, which makes it `out_for_delivery`, then marks it `delivered`.
- The customer, the restaurant or an admin can cancel an `accepted` order. The customer or an admin can cancel a `placed` one, which the restaurant rejects instead. Nobody can cancel once it is `preparing`.

## Rules worth knowing

- Money is a whole number of the smallest currency unit (cents, paise).
- `tax_rate_bps` is in basis points: 825 is 8.25%. Tax applies to the food, not the delivery fee, and half a cent rounds up.
- A cart holds dishes from one restaurant at a time.
- An order keeps the dish names and prices from the moment it was placed.
- Send a new `Idempotency-Key` for each checkout and reuse it when retrying. A retry returns the first order with status 200, even if the cart is empty or a dish has sold out since. The same key with a different body gets 422.
- Send `expected_total_cents` at checkout to be refused, not charged more, if a price changed.

## Customer questions

```sh
curl $API/faqs/ask -d '{"question":"my food is late, where is it?"}'
```

The reply has an `answer`, which is one saved FAQ, and up to 4 `suggestions`, which are FAQs that share words with the question. `answer` is `null` when nothing fits well enough, so show the suggestions or a way to reach a person.

Matching is by words, not meaning, and in English: "cancelling" matches "cancel", but "scrap my order" does not. Put other words customers use in `keywords`. Replies are always saved text; no AI is involved, and they don't look up the customer's own orders.

`api seed` adds starter FAQs about how this API works if there are none.

## Orders from an AI agent

An agent sends `AGENT_API_KEY` in the `X-API-Key` header. The key opens only the `/v1/agent` endpoints, so an agent that is tricked cannot read other customers' orders or act as an admin.

The customer needs no account. The agent gets a quote, reads the total back, and places that quote. A quote lasts an hour, is refused if prices changed, and never becomes more than one order, so retrying is safe. These orders belong to a built-in "Ordering agent" account and carry the customer's name and phone.

## Login limits

Within 15 minutes, 10 login attempts are allowed per email and IP address, 50 logins and sign-ups per IP address, and 100 logins per email. After that the reply is 429. Behind Cloud Run the caller's address is the last `X-Forwarded-For` entry; anywhere else the header is ignored.

## Not included yet

Online payment (orders are pay on delivery), password reset and email verification, live push updates, reviews and images. Only login and sign-up are rate limited.

## Test

Each test creates its own schema and drops it afterwards.

```sh
createdb food_test
TEST_DATABASE_URL='postgres://food:food@localhost:5432/food_test' go test -race ./...
```

Without `TEST_DATABASE_URL` the tests are skipped.
