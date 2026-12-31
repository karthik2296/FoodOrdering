package api_test

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

const agentKey = "test-agent-key-0123456789-0123456789"

// quoted opens a restaurant and returns a quote for two of dish 1 and one of dish 2.
func quoted(a *app) (owner, dish1 string, quote obj) {
	owner = a.user("owner", "owner")
	path, dish1, dish2 := a.restaurant(owner)
	return owner, dish1, a.call(201, agentKey, "POST", "/v1/agent/quotes",
		`{"restaurant_id":`+lastPart(path)+`,"items":[{"menu_item_id":`+lastPart(dish1)+`,"quantity":2},{"menu_item_id":`+lastPart(dish2)+`,"quantity":1}]}`)
}

func lastPart(path string) string { return path[strings.LastIndex(path, "/")+1:] }

func details(quote obj) obj {
	return obj{"quote_id": quote["quote_id"], "customer_name": "Asha", "phone": "(555) 010-0000", "delivery_address": "5 Oak Ave"}
}

func TestAgentOrder(t *testing.T) {
	a := newApp(t)
	owner, _, quote := quoted(a)
	a.equal("total", quote["total_cents"].(float64), quote["subtotal_cents"].(float64)+quote["delivery_fee_cents"].(float64)+quote["tax_cents"].(float64))
	a.equal("no order from a quote", len(a.list(owner, "/v1/orders")), 0)

	order := a.call(201, agentKey, "POST", "/v1/agent/orders", details(quote))
	a.equal("total", order["total_cents"], quote["total_cents"])
	a.equal("items", len(order["items"].([]any)), 2)
	again := a.call(200, agentKey, "POST", "/v1/agent/orders", details(quote))
	a.equal("retry", again["order_id"], order["order_id"])
	changed := details(quote)
	changed["delivery_address"] = "6 Oak Ave"
	a.call(409, agentKey, "POST", "/v1/agent/orders", changed)

	seen := a.list(owner, "/v1/orders")
	a.equal("orders", len(seen), 1)
	a.equal("name the restaurant sees", seen[0]["customer_name"], "Asha")

	look := func(want int, phone string) obj {
		return a.call(want, agentKey, "POST", "/v1/agent/orders/lookup", obj{"order_id": order["order_id"], "phone": phone})
	}
	a.equal("status", look(200, "555 010 0000")["status"], "placed")
	look(404, "5550100001")
	look(404, "")

	// Retrying still works once the quote has been cleaned up.
	a.exec(`DELETE FROM quotes`)
	a.call(200, agentKey, "POST", "/v1/agent/orders", details(quote))
}

func TestAgentOrderOnlyOnce(t *testing.T) {
	a := newApp(t)
	owner, _, quote := quoted(a)
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if code, raw := a.send(agentKey, "POST", "/v1/agent/orders", details(quote)); code != 200 && code != 201 {
				a.Errorf("got %d: %s", code, raw)
			}
		})
	}
	wg.Wait()
	a.equal("orders", len(a.list(owner, "/v1/orders")), 1)
}

func TestAgentQuoteRefused(t *testing.T) {
	a := newApp(t)
	owner, dish1, quote := quoted(a)
	a.call(200, owner, "PATCH", "/v1/menu-items/"+lastPart(dish1), obj{"price_cents": 1100})
	a.call(409, agentKey, "POST", "/v1/agent/orders", details(quote))
	a.exec(`UPDATE quotes SET total_cents = total_cents + 217, expires_at = now()`)
	a.call(409, agentKey, "POST", "/v1/agent/orders", details(quote))

	bad := details(quote)
	bad["phone"] = "no phone"
	a.call(400, agentKey, "POST", "/v1/agent/orders", bad)
	a.call(409, agentKey, "POST", "/v1/agent/quotes", `{"restaurant_id":999,"items":[{"menu_item_id":1,"quantity":1}]}`)
	a.call(409, agentKey, "POST", "/v1/agent/quotes", `{"restaurant_id":1,"items":[{"menu_item_id":999,"quantity":1}]}`)
	a.call(400, agentKey, "POST", "/v1/agent/quotes", `{"restaurant_id":1,"items":[]}`)
	a.call(400, agentKey, "POST", "/v1/agent/quotes",
		`{"restaurant_id":1,"items":[{"menu_item_id":1,"quantity":1},{"menu_item_id":1,"quantity":1}]}`)
}

func TestAgentKeyIsSeparate(t *testing.T) {
	a := newApp(t)
	customer := a.user("customer", "customer")
	for _, token := range []string{"", "wrong", customer} {
		a.call(401, token, "POST", "/v1/agent/quotes", obj{})
		a.call(401, token, "POST", "/v1/agent/orders", obj{})
		a.call(401, token, "POST", "/v1/agent/orders/lookup", obj{})
	}
	a.call(401, agentKey, "GET", "/v1/orders", nil)
	r := httptest.NewRequest("GET", "/v1/orders", nil)
	r.Header.Set("Authorization", "Bearer "+agentKey)
	w := httptest.NewRecorder()
	a.h.ServeHTTP(w, r)
	a.equal("agent key as a login token", w.Code, 401)
	a.call(401, "", "POST", "/v1/auth/login", obj{"email": "agent@agent.invalid", "password": ""})

	// An order placed through the app cannot be looked up by the agent.
	_, dish1, _ := quoted(a)
	a.call(200, customer, "PUT", "/v1/cart/items/"+lastPart(dish1), obj{"quantity": 2})
	o := a.call(201, customer, "POST", "/v1/orders", obj{"delivery_address": "5 Oak Ave", "phone": "5550100000"})
	a.equal("customer name", o["customer_name"], "customer")
	a.call(404, agentKey, "POST", "/v1/agent/orders/lookup", obj{"order_id": o["id"], "phone": "5550100000"})
}

func TestAgentOpenAPI(t *testing.T) {
	a := newApp(t)
	doc := a.call(200, "", "GET", "/v1/agent/openapi.json", nil)
	a.equal("server", doc["servers"].([]any)[0].(obj)["url"], "https://example.com")
	for path, methods := range doc["paths"].(obj) {
		for method := range methods.(obj) {
			code, _ := a.send("", strings.ToUpper(method), strings.ReplaceAll(path, "{id}", "0"), nil)
			if code == 404 || code == 405 {
				a.Errorf("%s %s is described but not served", method, path)
			}
		}
	}
}

func TestLoginRateLimit(t *testing.T) {
	a := newApp(t)
	a.user("customer", "customer")
	login := func(ip, email, password string) int {
		body, _ := json.Marshal(obj{"email": email, "password": password})
		r := httptest.NewRequest("POST", "/v1/auth/login", strings.NewReader(string(body)))
		// The first entry is what a client can forge.
		r.Header.Set("X-Forwarded-For", "203.0.113.99, "+ip)
		w := httptest.NewRecorder()
		a.h.ServeHTTP(w, r)
		return w.Code
	}
	const email = "customer@example.com"
	for range 10 {
		a.equal("wrong password", login("198.51.100.1", email, "nope"), 401)
	}
	a.equal("limited", login("198.51.100.1", email, "password1"), 429)
	a.equal("another address", login("198.51.100.2", email, "password1"), 200)
	a.equal("another account", login("198.51.100.1", "other@example.com", "nope"), 401)
	if _, err := a.db.Exec(context.Background(), `UPDATE rate_limits SET reset_at = now()`); err != nil {
		t.Fatal(err)
	}
	a.equal("after the wait", login("198.51.100.1", email, "password1"), 200)
}
