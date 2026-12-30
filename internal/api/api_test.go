package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/karthik2296/FoodOrdering/internal/api"
	"github.com/karthik2296/FoodOrdering/internal/store"
)

type obj = map[string]any

type app struct {
	*testing.T
	h  http.Handler
	st *store.Store
}

// newApp needs TEST_DATABASE_URL. It empties that database, so never point it
// at data you want to keep.
func newApp(t *testing.T) *app {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	ctx := context.Background()
	db, err := pgxpool.New(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `TRUNCATE users, restaurants, menu_items, cart_items, orders,
		order_items, order_events RESTART IDENTITY CASCADE`); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &app{t, api.New(st, strings.Repeat("s", 32), log), st}
}

func (a *app) send(token, method, path string, body any) (int, []byte) {
	var buf bytes.Buffer
	if raw, ok := body.(string); ok {
		buf.WriteString(raw)
	} else if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	return w.Code, w.Body.Bytes()
}

// call checks the status code and returns the JSON body.
func (a *app) call(want int, token, method, path string, body any) obj {
	a.Helper()
	code, raw := a.send(token, method, path, body)
	if code != want {
		a.Fatalf("%s %s: got %d, want %d: %s", method, path, code, want, raw)
	}
	var out obj
	if len(raw) > 0 && raw[0] == '{' {
		if err := json.Unmarshal(raw, &out); err != nil {
			a.Fatal(err)
		}
	}
	return out
}

func (a *app) list(token, path string) []obj {
	a.Helper()
	code, raw := a.send(token, "GET", path, nil)
	var out []obj
	if err := json.Unmarshal(raw, &out); code != 200 || err != nil || out == nil {
		a.Fatalf("GET %s: want a list, got %d: %s", path, code, raw)
	}
	return out
}

func (a *app) equal(what string, got, want any) {
	a.Helper()
	if fmt.Sprint(got) != fmt.Sprint(want) {
		a.Fatalf("%s: got %v, want %v", what, got, want)
	}
}

// user registers an account and returns its token. Driver and admin roles are
// granted directly in the store.
func (a *app) user(name, role string) string {
	a.Helper()
	signup := role
	if role == "driver" || role == "admin" {
		signup = "customer"
	}
	res := a.call(201, "", "POST", "/v1/auth/register",
		obj{"email": name + "@example.com", "name": name, "password": "password1", "role": signup})
	if signup != role {
		id := int64(res["user"].(obj)["id"].(float64))
		if _, err := a.st.SetUserRole(context.Background(), id, role); err != nil {
			a.Fatal(err)
		}
	}
	return res["token"].(string)
}

// restaurant opens a restaurant with two dishes, priced 1000 and 250, and a 300 delivery fee.
func (a *app) restaurant(owner string) (path, dish1, dish2 string) {
	a.Helper()
	r := a.call(201, owner, "POST", "/v1/restaurants", obj{"name": "Dosa House", "cuisine": "Indian",
		"address": "1 Main St", "delivery_fee_cents": 300, "min_order_cents": 1000, "is_open": true})
	path = fmt.Sprint("/v1/restaurants/", r["id"])
	m1 := a.call(201, owner, "POST", path+"/menu", obj{"name": "Masala Dosa", "price_cents": 1000})
	m2 := a.call(201, owner, "POST", path+"/menu", obj{"name": "Chai", "price_cents": 250})
	return path, fmt.Sprint(m1["id"]), fmt.Sprint(m2["id"])
}

var address = obj{"delivery_address": "22 Oak Avenue", "phone": "555-0100"}

func (a *app) order(customer, dish string) string {
	a.Helper()
	a.call(200, customer, "PUT", "/v1/cart/items/"+dish, obj{"quantity": 1})
	return fmt.Sprint("/v1/orders/", a.call(201, customer, "POST", "/v1/orders", address)["id"])
}

func (a *app) status(want int, token, order, status string) obj {
	a.Helper()
	return a.call(want, token, "POST", order+"/status", obj{"status": status})
}

func TestOrderFromCartToDelivery(t *testing.T) {
	a := newApp(t)
	owner, customer, driver := a.user("owner", "owner"), a.user("cust", "customer"), a.user("driver", "driver")
	_, dosa, chai := a.restaurant(owner)

	a.call(200, customer, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 5})
	a.call(200, customer, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 2}) // sets, does not add
	cart := a.call(200, customer, "PUT", "/v1/cart/items/"+chai, obj{"quantity": 3})
	a.equal("subtotal", cart["subtotal_cents"], 2750)
	a.equal("total", cart["total_cents"], 3050)

	o := a.call(201, customer, "POST", "/v1/orders", address)
	a.equal("order total", o["total_cents"], 3050)
	a.equal("status", o["status"], "placed")
	a.equal("cart after checkout", len(a.call(200, customer, "GET", "/v1/cart", nil)["items"].([]any)), 0)
	path := fmt.Sprint("/v1/orders/", o["id"])

	// Later menu changes must not alter the order.
	a.call(200, owner, "PATCH", "/v1/menu-items/"+dosa, obj{"price_cents": 9999, "name": "Renamed"})
	a.call(204, owner, "DELETE", "/v1/menu-items/"+chai, nil)

	a.equal("deliveries before ready", len(a.list(driver, "/v1/deliveries/available")), 0)
	for _, s := range []string{"accepted", "preparing", "ready"} {
		a.status(200, owner, path, s)
	}
	a.equal("deliveries when ready", len(a.list(driver, "/v1/deliveries/available")), 1)
	claim := fmt.Sprint("/v1/deliveries/", o["id"], "/claim")
	a.equal("claimed", a.call(200, driver, "POST", claim, nil)["status"], "out_for_delivery")
	a.call(409, driver, "POST", claim, nil)
	a.status(200, driver, path, "delivered")

	o = a.call(200, customer, "GET", path, nil)
	items := o["items"].([]any)
	a.equal("items", len(items), 2)
	a.equal("kept name", items[0].(obj)["name"], "Masala Dosa")
	a.equal("kept price", items[0].(obj)["price_cents"], 1000)
	a.equal("deleted dish id", items[1].(obj)["menu_item_id"], nil)
	var history []string
	for _, e := range o["history"].([]any) {
		history = append(history, e.(obj)["status"].(string))
	}
	a.equal("history", history, "[placed accepted preparing ready out_for_delivery delivered]")
}

func TestCheckoutRefusals(t *testing.T) {
	a := newApp(t)
	owner, customer := a.user("owner", "owner"), a.user("cust", "customer")
	rest, dosa, chai := a.restaurant(owner)

	a.call(409, customer, "POST", "/v1/orders", address) // empty cart
	a.call(200, customer, "PUT", "/v1/cart/items/"+chai, obj{"quantity": 1})
	a.call(409, customer, "POST", "/v1/orders", address) // below the minimum
	a.call(200, customer, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 1})
	a.call(400, customer, "POST", "/v1/orders", obj{"phone": "555-0100"})

	a.call(200, owner, "PATCH", rest, obj{"is_open": false})
	a.call(409, customer, "POST", "/v1/orders", address)
	a.call(200, owner, "PATCH", rest, obj{"is_open": true})

	a.call(200, owner, "PATCH", "/v1/menu-items/"+chai, obj{"is_available": false})
	a.call(409, customer, "POST", "/v1/orders", address)
	a.call(200, customer, "DELETE", "/v1/cart/items/"+chai, nil)

	a.call(200, owner, "PATCH", "/v1/menu-items/"+dosa, obj{"price_cents": 1100})
	stale := obj{"delivery_address": "22 Oak Avenue", "phone": "555-0100", "expected_total_cents": 1300}
	a.call(409, customer, "POST", "/v1/orders", stale)
	stale["expected_total_cents"] = 1400
	a.call(201, customer, "POST", "/v1/orders", stale)
}

func TestCartHoldsOneRestaurant(t *testing.T) {
	a := newApp(t)
	owner, customer := a.user("owner", "owner"), a.user("cust", "customer")
	_, first, _ := a.restaurant(owner)
	_, second, _ := a.restaurant(owner)
	a.call(200, customer, "PUT", "/v1/cart/items/"+first, obj{"quantity": 1})
	a.call(409, customer, "PUT", "/v1/cart/items/"+second, obj{"quantity": 1})
	a.call(204, customer, "DELETE", "/v1/cart", nil)
	a.call(200, customer, "PUT", "/v1/cart/items/"+second, obj{"quantity": 1})
}

func TestAccessRules(t *testing.T) {
	a := newApp(t)
	owner, rival := a.user("owner", "owner"), a.user("rival", "owner")
	customer, stranger := a.user("cust", "customer"), a.user("stranger", "customer")
	driver, admin := a.user("driver", "driver"), a.user("admin", "admin")
	rest, dosa, _ := a.restaurant(owner)
	order := a.order(customer, dosa)

	a.call(401, "", "GET", "/v1/orders", nil)
	a.call(401, "not-a-token", "GET", "/v1/me", nil)
	a.call(403, customer, "POST", "/v1/restaurants", obj{"name": "x", "cuisine": "x", "address": "x"})
	a.call(403, rival, "PATCH", rest, obj{"name": "Mine now"})
	a.call(403, rival, "POST", rest+"/menu", obj{"name": "x", "price_cents": 1})
	a.call(403, rival, "PATCH", "/v1/menu-items/"+dosa, obj{"price_cents": 1})
	a.call(403, rival, "DELETE", "/v1/menu-items/"+dosa, nil)
	a.call(403, customer, "GET", "/v1/deliveries/available", nil)
	a.call(403, customer, "GET", "/v1/admin/users", nil)

	for _, who := range []string{rival, stranger, driver} {
		a.call(404, who, "GET", order, nil)
		a.status(404, who, order, "cancelled")
		a.equal("others' orders", len(a.list(who, "/v1/orders")), 0)
	}
	for _, who := range []string{customer, owner, admin} {
		a.equal("own orders", len(a.list(who, "/v1/orders?status=placed")), 1)
	}

	a.status(409, customer, order, "accepted") // not the customer's decision
	a.status(409, owner, order, "delivered")   // skips steps
	a.status(200, owner, order, "accepted")
	a.status(409, customer, order, "cancelled") // too late
	a.status(200, admin, order, "cancelled")
	a.status(409, admin, order, "accepted") // final
}

func TestAccounts(t *testing.T) {
	a := newApp(t)
	customer, admin := a.user("cust", "customer"), a.user("admin", "admin")
	reg := func(email, password, role string) obj {
		return obj{"email": email, "name": "N", "password": password, "role": role}
	}
	a.call(409, "", "POST", "/v1/auth/register", reg("CUST@example.com", "password1", ""))
	a.call(400, "", "POST", "/v1/auth/register", reg("a@example.com", "password1", "admin"))
	a.call(400, "", "POST", "/v1/auth/register", reg("a@example.com", "password1", "driver"))
	a.call(400, "", "POST", "/v1/auth/register", reg("a@example.com", "short", ""))
	a.call(400, "", "POST", "/v1/auth/register", reg("nope", "password1", ""))

	a.call(200, "", "POST", "/v1/auth/login", obj{"email": "Cust@Example.com", "password": "password1"})
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "cust@example.com", "password": "wrong-one"})
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "nobody@example.com", "password": "password1"})

	// A new role applies to the token the user already holds.
	id := a.call(200, customer, "GET", "/v1/me", nil)["id"]
	a.call(200, admin, "PATCH", fmt.Sprint("/v1/admin/users/", id), obj{"role": "driver"})
	a.list(customer, "/v1/deliveries/available")
	self := a.call(200, admin, "GET", "/v1/me", nil)
	a.call(409, admin, "PATCH", fmt.Sprint("/v1/admin/users/", self["id"]), obj{"role": "customer"})
	if _, raw := a.send(admin, "GET", "/v1/admin/users", nil); bytes.Contains(raw, []byte("$2a$")) {
		t.Fatal("password hash leaked")
	}
}

func TestSearchAndBadInput(t *testing.T) {
	a := newApp(t)
	owner := a.user("owner", "owner")
	a.equal("no restaurants", len(a.list("", "/v1/restaurants")), 0)
	rest, dosa, _ := a.restaurant(owner)
	for query, want := range map[string]int{"q=dosa+house": 1, "q=CHAI": 1, "q=pizza": 0, "q=%25": 0,
		"cuisine=indian": 1, "cuisine=thai": 0, "open=true": 1, "offset=1": 0} {
		a.equal(query, len(a.list("", "/v1/restaurants?"+query)), want)
	}
	a.equal("menu", len(a.list("", rest+"/menu")), 2)

	a.call(404, "", "GET", "/v1/restaurants/999", nil)
	a.call(404, "", "GET", "/v1/restaurants/999/menu", nil)
	a.call(400, "", "GET", "/v1/restaurants/abc", nil)
	a.call(400, "", "GET", "/v1/restaurants?limit=1000", nil)
	a.call(400, "", "GET", "/v1/restaurants?q=%00", nil)
	a.call(400, owner, "POST", rest+"/menu", obj{"name": "x"})
	a.call(400, owner, "POST", rest+"/menu", obj{"name": "x", "price_cents": -1})
	a.call(400, owner, "POST", rest+"/menu", obj{"name": "x", "price_cents": 1, "typo": 1})
	a.call(400, owner, "POST", rest+"/menu", `{"name":`)
	a.call(400, owner, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 0})
	a.call(413, owner, "POST", rest+"/menu", `{"name":"`+strings.Repeat("x", 2<<20)+`"}`)
}

// race sends the same request many times at once and counts the successes.
func (a *app) race(ok int, method, path string, body any, tokens ...string) int {
	var wg sync.WaitGroup
	codes := make([]int, 10)
	for i := range codes {
		wg.Go(func() { codes[i], _ = a.send(tokens[i%len(tokens)], method, path, body) })
	}
	wg.Wait()
	n := 0
	for _, c := range codes {
		if c == ok {
			n++
		} else if c != 409 {
			a.Errorf("%s %s: unexpected status %d", method, path, c)
		}
	}
	return n
}

func TestConcurrentRequests(t *testing.T) {
	a := newApp(t)
	owner, customer := a.user("owner", "owner"), a.user("cust", "customer")
	d1, d2 := a.user("d1", "driver"), a.user("d2", "driver")
	_, dosa, _ := a.restaurant(owner)

	a.call(200, customer, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 1})
	a.equal("orders from one cart", a.race(201, "POST", "/v1/orders", address, customer), 1)

	o := a.list(customer, "/v1/orders")[0]
	for _, s := range []string{"accepted", "preparing", "ready"} {
		a.status(200, owner, fmt.Sprint("/v1/orders/", o["id"]), s)
	}
	a.equal("drivers per order", a.race(200, "POST", fmt.Sprint("/v1/deliveries/", o["id"], "/claim"), nil, d1, d2), 1)
}
