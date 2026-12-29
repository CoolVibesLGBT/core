package billing

import (
	"context"
	"core/constants"
	"core/models/payment"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

func testGateway(t *testing.T, fn http.HandlerFunc) *Gateway {
	t.Helper()
	server := httptest.NewServer(fn)
	t.Cleanup(server.Close)
	g, err := New(Config{Key: "sk_test_fixture", SnapshotSecret: "whsec_snapshot", ThinSecret: "whsec_thin", Monthly: "price_month", Yearly: "price_year", WebOrigin: "https://test.invalid/"})
	if err != nil {
		t.Fatal(err)
	}
	g.client = stripe.NewClient(g.config.Key, stripe.WithBackends(stripe.NewBackendsWithConfig(&stripe.BackendConfig{
		URL: stripe.String(server.URL), HTTPClient: server.Client(), MaxNetworkRetries: stripe.Int64(0),
	})))
	return g
}

func TestSignedSubscriptionNotices(t *testing.T) {
	g := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/subscriptions/sub_123" {
			t.Errorf("unexpected resource %s", r.URL)
		}
		_, _ = fmt.Fprint(w, `{"id":"sub_123","customer":"cus_test","livemode":false}`)
	})
	snapshot := `{"object":"event","id":"evt_1","type":"customer.subscription.updated","livemode":false,"data":{"object":{"object":"subscription","id":"sub_123","customer":"cus_test","status":"active"}}}`
	thin := `{"object":"v2.core.event","id":"evt_2","type":"v1.customer.subscription.deleted","livemode":false,"related_object":{"id":"sub_123","url":"https://unused.invalid"}}`
	for _, tc := range []struct {
		name, body, secret, want string
		thin, invalid            bool
	}{
		{"snapshot", snapshot, g.config.SnapshotSecret, "cus_test", false, false},
		{"thin", thin, g.config.ThinSecret, "cus_test", true, false},
		{"wrong destination", thin, g.config.SnapshotSecret, "", true, true},
		{"wrong mode", strings.Replace(snapshot, "false", "true", 1), g.config.SnapshotSecret, "", false, true},
		{"modified body", snapshot, g.config.SnapshotSecret, "", false, true},
		{"old timestamp", snapshot, g.config.SnapshotSecret, "", false, true},
		{"invalid json", "{", g.config.SnapshotSecret, "", false, true},
		{"invalid resource", strings.Replace(thin, "sub_123", "../other", 1), g.config.ThinSecret, "", true, true},
		{"unrelated", strings.Replace(snapshot, "customer.subscription.updated", "invoice.paid", 1), g.config.SnapshotSecret, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			now := time.Now()
			if tc.name == "old timestamp" {
				now = now.Add(-time.Hour)
			}
			body := []byte(tc.body)
			sig := webhook.GenerateTestSignedPayload(&webhook.UnsignedPayload{Payload: body, Secret: tc.secret, Timestamp: now})
			if tc.name == "modified body" {
				body = append(body, ' ')
			}
			got, err := g.EventCustomer(context.Background(), tc.thin, body, sig.Header)
			if got != tc.want || (err != nil) != tc.invalid {
				t.Fatalf("customer=%q err=%v", got, err)
			}
		})
	}
}

func TestCurrentStripeSubscriptionState(t *testing.T) {
	for _, tc := range []struct {
		status, price  string
		active, manage bool
	}{
		{"active", "price_month", true, true}, {"trialing", "price_year", true, true},
		{"past_due", "price_month", false, true}, {"unpaid", "price_year", false, true},
		{"incomplete", "price_month", false, true}, {"canceled", "price_year", false, false},
		{"incomplete_expired", "price_year", false, false}, {"active", "price_other", false, false},
	} {
		t.Run(tc.status+tc.price, func(t *testing.T) {
			g := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/v1/subscriptions" || r.URL.Query().Get("customer") != "cus_test" || r.URL.Query().Get("status") != "all" {
					t.Errorf("unexpected list %s", r.URL)
				}
				_, _ = fmt.Fprintf(w, `{"object":"list","data":[{"id":"sub_123","customer":"cus_test","status":%q,"items":{"data":[{"price":{"id":%q}}]}}]}`, tc.status, tc.price)
			})
			state, err := g.Subscriptions(context.Background(), "cus_test")
			if err != nil || state.Active != tc.active || state.Manage != tc.manage {
				t.Fatalf("%+v err=%v", state, err)
			}
		})
	}
}

func TestStripeHostedSessions(t *testing.T) {
	const open = `{"id":"cs_open","customer":"cus_test","mode":"subscription","status":"open","url":"https://checkout.stripe.com/c/pay/test"}`
	var created int
	g := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/customers":
			if r.Header.Get("Idempotency-Key") == "" {
				t.Error("customer retry key missing")
			}
			_, _ = fmt.Fprint(w, `{"id":"cus_test"}`)
		case "/v1/prices/price_month", "/v1/prices/price_year":
			id, interval, cents := "price_month", "month", 1199
			if strings.HasSuffix(r.URL.Path, "year") {
				id, interval, cents = "price_year", "year", 8999
			}
			_, _ = fmt.Fprintf(w, `{"id":%q,"currency":"usd","active":true,"unit_amount":%d,"billing_scheme":"per_unit","recurring":{"interval":%q,"interval_count":1,"usage_type":"licensed"}}`, id, cents, interval)
		case "/v1/checkout/sessions":
			created++
			wantPrice := "price_month"
			if created > 1 {
				wantPrice = "price_year"
			}
			if r.Header.Get("Idempotency-Key") == "" || r.FormValue("mode") != "subscription" || r.FormValue("customer") != "cus_test" || r.FormValue("line_items[0][price]") != wantPrice || r.FormValue("success_url") != "https://test.invalid/premium?checkout=return" {
				t.Errorf("unexpected checkout %+v", r.Form)
			}
			_, _ = fmt.Fprint(w, open)
		case "/v1/checkout/sessions/cs_open":
			_, _ = fmt.Fprint(w, open)
		case "/v1/checkout/sessions/cs_open/expire":
			_, _ = fmt.Fprint(w, `{"id":"cs_open","status":"expired"}`)
		case "/v1/billing_portal/sessions":
			if r.FormValue("customer") != "cus_test" || r.FormValue("return_url") != "https://test.invalid/premium" {
				t.Error("invalid portal")
			}
			_, _ = fmt.Fprint(w, `{"customer":"cus_test","url":"https://billing.stripe.com/p/session/test"}`)
		default:
			t.Errorf("unexpected path %s", r.URL)
			w.WriteHeader(400)
		}
	})
	ctx := context.Background()
	id, err := g.CreateCustomer(ctx, uuid.New())
	if err != nil || id != "cus_test" {
		t.Fatal(id, err)
	}
	a := payment.PremiumAccount{CustomerID: id}
	for _, cycle := range []string{"monthly", "monthly", "yearly"} {
		link, err := g.Checkout(ctx, &a, cycle)
		if err != nil || link != "https://checkout.stripe.com/c/pay/test" {
			t.Fatal(link, err)
		}
	}
	if created != 2 || a.PriceID != "price_year" {
		t.Fatal("checkout was not reused or replaced")
	}
	if link, err := g.Portal(ctx, id); err != nil || link != "https://billing.stripe.com/p/session/test" {
		t.Fatal(link, err)
	}
	for _, raw := range []string{"https://checkout.stripe.com.evil.invalid/x", "http://checkout.stripe.com/x", "https://name@checkout.stripe.com/x"} {
		if _, err := hostedLink(raw, "checkout.stripe.com"); !errors.Is(err, constants.ErrBillingUnavailable) {
			t.Fatal(raw)
		}
	}
}

func TestRejectUnexpectedAmountAndIncompleteSubscriptionResult(t *testing.T) {
	g := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/subscriptions" {
			_, _ = fmt.Fprint(w, `{}`)
			return
		}
		if r.URL.Path != "/v1/prices/price_month" {
			t.Error("created checkout despite price mismatch")
		}
		_, _ = fmt.Fprint(w, `{"id":"price_month","active":true,"unit_amount":11999,"currency":"usd","billing_scheme":"per_unit","recurring":{"interval":"month","interval_count":1,"usage_type":"licensed"}}`)
	})
	if _, err := g.Checkout(context.Background(), &payment.PremiumAccount{CustomerID: "cus_test"}, "monthly"); err == nil {
		t.Fatal("wrong price")
	}
	if _, err := g.Subscriptions(context.Background(), "cus_test"); err == nil {
		t.Fatal("malformed list must not revoke access")
	}
}

func TestStopOnlyPremiumRenewal(t *testing.T) {
	var updated bool
	g := testGateway(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/subscriptions":
			_, _ = fmt.Fprint(w, `{"object":"list","data":[{"id":"sub_1","customer":"cus_owner","status":"active","items":{"data":[{"price":{"id":"price_year"}}]}},{"id":"sub_other","customer":"cus_owner","status":"active","items":{"data":[{"price":{"id":"price_other"}}]}}]}`)
		case "/v1/subscriptions/sub_1":
			if r.Method != "POST" || r.FormValue("cancel_at_period_end") != "true" {
				t.Error("wrong renewal update")
			}
			updated = true
			_, _ = fmt.Fprint(w, `{"id":"sub_1","cancel_at_period_end":true}`)
		default:
			t.Error("unexpected billing operation", r.URL)
		}
	})
	if err := g.StopRenewal(context.Background(), payment.PremiumAccount{CustomerID: "cus_owner"}); err != nil || !updated {
		t.Fatal(updated, err)
	}
}
