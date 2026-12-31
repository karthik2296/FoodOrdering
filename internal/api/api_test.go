package api_test

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"golang.org/x/crypto/bcrypt"

	"github.com/karthik2296/FoodOrdering/internal/api"
	"github.com/karthik2296/FoodOrdering/internal/store"
)

type obj = map[string]any

type app struct {
	*testing.T
	h  http.Handler
	st *store.Store
	db *pgxpool.Pool
}

// newApp needs TEST_DATABASE_URL. Each test gets its own schema, dropped at the
// end, so tests run in parallel and leave other data in the database alone.
func newApp(t *testing.T) *app {
	t.Helper()
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("TEST_DATABASE_URL is not set")
	}
	t.Parallel()
	ctx := context.Background()
	schema := "test_" + strings.ToLower(rand.Text())
	admin, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := admin.Exec(ctx, "DROP SCHEMA "+schema+" CASCADE"); err != nil {
			t.Error(err)
		}
		admin.Close(ctx)
	})
	return start(t, url, schema)
}

// start connects to a schema the way a newly started server would.
func start(t *testing.T, url, schema string) *app {
	t.Helper()
	ctx := context.Background()
	cfg, err := pgxpool.ParseConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	cfg.MaxConns = 8
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(db.Close)
	st := store.New(db)
	if err := st.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	return &app{t, api.New(st, log, api.Options{AgentKey: agentKey, BehindProxy: true}), st, db}
}

func (a *app) exec(sql string, args ...any) {
	a.Helper()
	if _, err := a.db.Exec(context.Background(), sql, args...); err != nil {
		a.Fatal(err)
	}
}

func (a *app) send(token, method, path string, body any) (int, []byte) {
	return a.sendKey("", token, method, path, body)
}

// sendKey also sets the Idempotency-Key header, unless key is empty.
func (a *app) sendKey(key, token, method, path string, body any) (int, []byte) {
	var buf bytes.Buffer
	if raw, ok := body.(string); ok {
		buf.WriteString(raw)
	} else if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	r := httptest.NewRequest(method, path, &buf)
	if token == agentKey {
		r.Header.Set("X-API-Key", token)
	} else if token != "" {
		r.Header.Set("Authorization", "Bearer "+token)
	}
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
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

// user registers an account and returns its token. Roles other than customer are
// granted directly in the store.
func (a *app) user(name, role string) string {
	a.Helper()
	res := a.call(201, "", "POST", "/v1/auth/register",
		obj{"email": name + "@example.com", "name": name, "password": "password1"})
	if role != "customer" {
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
	return a.call(want, token, "PATCH", order+"/status", obj{"status": status})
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

	a.call(403, owner, "POST", "/v1/orders", address)
	a.call(403, driver, "GET", "/v1/cart", nil)
}

// TestStatusRules tries every status change, by every party, from every status.
func TestStatusRules(t *testing.T) {
	a := newApp(t)
	tokens := map[string]string{"customer": a.user("cust", "customer"), "owner": a.user("owner", "owner"),
		"driver": a.user("driver", "driver"), "admin": a.user("admin", "admin")}
	_, dosa, _ := a.restaurant(tokens["owner"])
	order := a.order(tokens["customer"], dosa)
	a.exec(`UPDATE orders SET driver_id = (SELECT id FROM users WHERE role = 'driver')`)

	allowed := map[string]string{ // "from to": who may do it
		"placed accepted":            "owner admin",
		"placed rejected":            "owner admin",
		"placed cancelled":           "customer admin",
		"accepted preparing":         "owner admin",
		"accepted cancelled":         "customer owner admin",
		"preparing ready":            "owner admin",
		"out_for_delivery delivered": "driver admin",
	}
	for _, from := range store.Statuses {
		for _, to := range store.Statuses {
			for who, token := range tokens {
				a.exec(`UPDATE orders SET status = $1`, from)
				want := 409
				if slices.Contains(strings.Fields(allowed[from+" "+to]), who) {
					want = 200
				}
				if code, raw := a.send(token, "PATCH", order+"/status", obj{"status": to}); code != want {
					t.Errorf("%s: %s to %s: got %d, want %d: %s", who, from, to, code, want, raw)
				}
			}
		}
	}
	a.status(400, tokens["admin"], order, "eaten")
}

func TestTaxIsExact(t *testing.T) {
	a := newApp(t)
	owner, customer := a.user("owner", "owner"), a.user("cust", "customer")
	rest, dosa, chai := a.restaurant(owner)
	a.call(400, owner, "PATCH", rest, obj{"tax_rate_bps": 10001})
	a.call(400, owner, "PATCH", rest, obj{"tax_rate_bps": -1})
	a.call(200, owner, "PATCH", rest, obj{"tax_rate_bps": 825})
	a.call(200, owner, "PATCH", "/v1/menu-items/"+dosa, obj{"price_cents": 1099})
	a.call(200, customer, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 2})
	a.call(200, customer, "PUT", "/v1/cart/items/"+chai, obj{"quantity": 1})
	a.call(400, customer, "POST", "/v1/orders", obj{"delivery_address": "22 Oak Avenue", "phone": "555-0100", "total_cents": 1})
	o := a.call(201, customer, "POST", "/v1/orders", address)
	a.equal("subtotal", o["subtotal_cents"], 2448)
	a.equal("tax", o["tax_cents"], 202) // 201.96
	a.equal("total", o["total_cents"], 2950)

	// 8.25% of 200 is exactly 16.5 cents, which rounds up.
	a.call(200, owner, "PATCH", rest, obj{"min_order_cents": 0})
	a.call(200, owner, "PATCH", "/v1/menu-items/"+chai, obj{"price_cents": 200})
	cart := a.call(200, customer, "PUT", "/v1/cart/items/"+chai, obj{"quantity": 1})
	a.equal("half a cent", cart["tax_cents"], 17)
}

func TestIdempotentCheckout(t *testing.T) {
	a := newApp(t)
	owner, customer, other := a.user("owner", "owner"), a.user("cust", "customer"), a.user("other", "customer")
	rest, dosa, _ := a.restaurant(owner)
	for _, c := range []string{customer, other} {
		a.call(200, c, "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 1})
	}

	var created, repeated atomic.Int32
	var ids sync.Map
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			code, raw := a.sendKey("key-1", customer, "POST", "/v1/orders", address)
			switch code {
			case 201:
				created.Add(1)
			case 200:
				repeated.Add(1)
			default:
				t.Errorf("got %d: %s", code, raw)
			}
			var o obj
			_ = json.Unmarshal(raw, &o)
			ids.Store(o["id"], true)
		})
	}
	wg.Wait()
	a.equal("created", created.Load(), 1)
	a.equal("repeated", repeated.Load(), 49)
	distinct := 0
	ids.Range(func(any, any) bool { distinct++; return true })
	a.equal("distinct ids", distinct, 1)
	a.equal("orders", len(a.list(customer, "/v1/orders")), 1)

	// A retry still works once the dish has sold out and the restaurant closed.
	a.call(200, owner, "PATCH", "/v1/menu-items/"+dosa, obj{"is_available": false})
	a.call(200, owner, "PATCH", rest, obj{"is_open": false})
	code, _ := a.sendKey("key-1", customer, "POST", "/v1/orders", address)
	a.equal("late retry", code, 200)
	code, raw := a.sendKey("key-1", customer, "POST", "/v1/orders", obj{"delivery_address": "Elsewhere", "phone": "555-0100"})
	a.equal("different body", code, 422)
	a.equal("error shape", strings.TrimSpace(string(raw)),
		`{"error":{"code":"idempotency_key_reused","message":"that Idempotency-Key was already used for a different request"}}`)
	a.call(200, owner, "PATCH", "/v1/menu-items/"+dosa, obj{"is_available": true})
	a.call(200, owner, "PATCH", rest, obj{"is_open": true})
	code, _ = a.sendKey("key-1", other, "POST", "/v1/orders", address)
	a.equal("same key, other customer", code, 201)
	code, _ = a.sendKey(strings.Repeat("k", 201), other, "POST", "/v1/orders", address)
	a.equal("long key", code, 400)
}

func TestSessions(t *testing.T) {
	a := newApp(t)
	first := a.user("cust", "customer")
	login := func() string {
		return a.call(200, "", "POST", "/v1/auth/login", obj{"email": "cust@example.com", "password": "password1"})["token"].(string)
	}
	second := login()
	a.call(401, "", "POST", "/v1/auth/logout", nil)
	a.call(204, first, "POST", "/v1/auth/logout", nil)
	a.call(401, first, "GET", "/v1/me", nil)
	a.call(200, second, "GET", "/v1/me", nil)
	a.exec(`UPDATE sessions SET expires_at = now() - interval '1 second'`)
	a.call(401, second, "GET", "/v1/me", nil)
	login()
	var n int
	if err := a.db.QueryRow(context.Background(), `SELECT count(*) FROM sessions`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	a.equal("sessions after expired ones are cleared", n, 1)

	// Accounts from the first version have bcrypt hashes.
	a.exec(`UPDATE users SET password_hash = '$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy'`)
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "cust@example.com", "password": "password1"})
	hash, err := bcrypt.GenerateFromPassword([]byte("old password"), bcrypt.MinCost)
	if err != nil {
		t.Fatal(err)
	}
	a.exec(`UPDATE users SET password_hash = $1`, string(hash))
	a.call(200, "", "POST", "/v1/auth/login", obj{"email": "cust@example.com", "password": "old password"})
}

func TestDataSurvivesRestart(t *testing.T) {
	a := newApp(t)
	owner, customer := a.user("owner", "owner"), a.user("cust", "customer")
	_, dosa, _ := a.restaurant(owner)
	order := a.order(customer, dosa)
	schema := a.db.Config().ConnConfig.RuntimeParams["search_path"]
	a.db.Close()

	b := start(t, os.Getenv("TEST_DATABASE_URL"), schema)
	b.equal("total", b.call(200, customer, "GET", order, nil)["total_cents"], 1300)
	b.equal("menu", len(b.list("", "/v1/restaurants/1/menu")), 2)
}

func TestSeedTwice(t *testing.T) {
	a := newApp(t)
	for range 2 {
		if err := a.st.Seed(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	a.equal("restaurants", len(a.list("", "/v1/restaurants")), 2)
	a.equal("menu", len(a.list("", "/v1/restaurants/1/menu")), 3)
	a.equal("faqs", len(a.list("", "/v1/faqs")), 7)
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "sample-owner@example.com", "password": ""})
}

func TestAskFAQ(t *testing.T) {
	a := newApp(t)
	ask := func(q string) obj {
		t.Helper()
		return a.call(200, "", "POST", "/v1/faqs/ask", obj{"question": q})
	}
	a.equal("no FAQs saved", ask("Where is my order?"), obj{"answer": nil, "suggestions": []any{}})
	if err := a.st.Seed(context.Background()); err != nil {
		t.Fatal(err)
	}

	const (
		where    = "Where is my order?"
		cancel   = "How do I cancel my order?"
		pay      = "How can I pay?"
		fee      = "Is there a delivery fee or a minimum order?"
		several  = "Can I order from more than one restaurant?"
		change   = "Can I change my order after placing it?"
		checkout = "Why can't I check out?"
	)
	for q, want := range map[string]string{
		"where is my order":                      where,
		"WHERE'S MY ORDER???":                    where,
		"My food is late":                        where,
		"how long until my food arrives":         where,
		"has my order arrived yet?":              where,
		"i want to cancel":                       cancel,
		"Cancelling an order I made by mistake":  cancel,
		"how do I pay for my order":              pay,
		"Do you take cards?":                     pay,
		"how much is the delivery fee":           fee,
		"can i order from two restaurants":       several,
		"I need to change the address":           change,
		"checkout is not working, I get errors":  checkout,
		"do you sell pizza":                      "",
		"Can I order a birthday cake for Friday": "",
		"what is the weather":                    "",
		"?":                                      "",
		"' | & ! :* <-> (":                       "",
	} {
		got := ""
		if f, ok := ask(q)["answer"].(obj); ok {
			got = f["question"].(string)
		}
		if got != want {
			t.Errorf("%q: got %q, want %q", q, got, want)
		}
	}
	// A weak match is offered as a suggestion, not as the answer.
	if n := len(ask("Can I order a birthday cake for Friday")["suggestions"].([]any)); n == 0 {
		t.Error("want suggestions for a weak match")
	}

	for _, body := range []any{obj{}, obj{"question": " "}, obj{"question": "a\x00b"}, obj{"question": strings.Repeat("a", 501)}, "nope"} {
		a.call(400, "", "POST", "/v1/faqs/ask", body)
	}
}

func TestManageFAQs(t *testing.T) {
	a := newApp(t)
	admin := a.user("admin", "admin")
	in := obj{"question": "Do you cater?", "answer": "Yes."}

	a.call(401, "", "POST", "/v1/faqs", in)
	for _, role := range []string{"customer", "owner", "driver"} {
		u := a.user(role, role)
		a.call(403, u, "POST", "/v1/faqs", in)
		a.call(403, u, "PATCH", "/v1/faqs/1", in)
		a.call(403, u, "DELETE", "/v1/faqs/1", nil)
	}
	a.call(400, admin, "POST", "/v1/faqs", obj{"question": "No answer?"})
	a.call(400, admin, "POST", "/v1/faqs", obj{"question": "", "answer": "Yes."})

	path := fmt.Sprint("/v1/faqs/", a.call(201, admin, "POST", "/v1/faqs", in)["id"])
	ask := func() any {
		return a.call(200, "", "POST", "/v1/faqs/ask", obj{"question": "wedding"})["answer"]
	}
	a.equal("before the keyword", ask(), nil)
	got := a.call(200, admin, "PATCH", path, obj{"keywords": "weddings parties"})
	a.equal("kept answer", got["answer"], "Yes.")
	a.equal("after the keyword", ask(), got)
	a.equal("list", a.list("", "/v1/faqs"), []obj{got})

	a.call(204, admin, "DELETE", path, nil)
	a.call(404, admin, "DELETE", path, nil)
	a.call(404, admin, "PATCH", path, in)
	a.equal("after delete", len(a.list("", "/v1/faqs")), 0)
}

func TestAccounts(t *testing.T) {
	a := newApp(t)
	customer, admin := a.user("cust", "customer"), a.user("admin", "admin")
	reg := func(email, password string) obj {
		return obj{"email": email, "name": "N", "password": password}
	}
	a.call(409, "", "POST", "/v1/auth/register", reg("CUST@example.com", "password1"))
	a.call(400, "", "POST", "/v1/auth/register", obj{"email": "a@example.com", "name": "N", "password": "password1", "role": "owner"})
	a.call(400, "", "POST", "/v1/auth/register", reg("a@example.com", "short"))
	a.call(400, "", "POST", "/v1/auth/register", reg("nope", "password1"))
	a.call(400, "", "POST", "/v1/auth/register", reg("a\x00@example.com", "password1"))
	a.call(400, "", "POST", "/v1/auth/register", obj{"email": "a@example.com", "name": "a\x00b", "password": "password1"})

	a.call(200, "", "POST", "/v1/auth/login", obj{"email": "Cust@Example.com", "password": "password1"})
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "cust@example.com", "password": "wrong-one"})
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "nobody@example.com", "password": "password1"})

	// A new role applies to the token the user already holds.
	id := a.call(200, customer, "GET", "/v1/me", nil)["id"]
	a.call(200, admin, "PATCH", fmt.Sprint("/v1/admin/users/", id), obj{"role": "driver"})
	a.list(customer, "/v1/deliveries/available")
	self := a.call(200, admin, "GET", "/v1/me", nil)
	a.call(409, admin, "PATCH", fmt.Sprint("/v1/admin/users/", self["id"]), obj{"role": "customer"})
	if _, raw := a.send(admin, "GET", "/v1/admin/users", nil); bytes.Contains(raw, []byte("pbkdf2")) {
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
	a.call(400, "", "GET", "/v1/restaurants?q=%ff", nil)
	a.call(400, owner, "POST", rest+"/menu", obj{"name": "x"})
	a.call(400, owner, "POST", rest+"/menu", obj{"name": "x", "price_cents": -1})
	a.call(400, owner, "POST", rest+"/menu", obj{"name": "x", "price_cents": 1, "typo": 1})
	a.call(400, owner, "POST", rest+"/menu", `{"name":`)
	a.call(400, a.user("cust", "customer"), "PUT", "/v1/cart/items/"+dosa, obj{"quantity": 0})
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
