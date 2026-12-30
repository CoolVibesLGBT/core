package billing

import (
	"core/models/payment"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func TestKewlCheckoutVerification(t *testing.T) {
	r := payment.GatewayReceipt{PaymentID: uuid.New(), OrderID: uuid.NewString(), UserID: "buyer", Amount: "2.51", Currency: "USD", Expected: "251"}
	e := payment.GatewayEvent{DomainID: uuid.New(), MerchantID: uuid.New()}
	data := payment.PaymentHistory{ID: r.PaymentID, Order: r.OrderID, Customer: r.UserID, Amount: r.Amount, Currency: r.Currency, Status: "paid", Outcome: "exact", Expected: r.Expected, Matched: r.Expected}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != "GET" || req.URL.Path != "/api/v1/payment/info" || req.URL.Query().Get("order_id") != data.Order || req.Header.Get("X-API-Key") != "key" || req.Header.Get("X-API-Secret") != "" {
			t.Error("order lookup")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "ok", "data": data})
	}))
	defer server.Close()
	g := Kewl{client: server.Client(), domain: e.DomainID, merchant: e.MerchantID, key: "key", secret: "unused"}
	g.options.Origin = server.URL
	if err := g.VerifyCheckout(t.Context(), e, r); err != nil {
		t.Fatal(err)
	}
	r.Amount = "2.52"
	if err := g.VerifyCheckout(t.Context(), e, r); err == nil {
		t.Fatal("wrong order amount")
	}
	r.Amount = data.Amount
	r.Expected = "250"
	if err := g.VerifyCheckout(t.Context(), e, r); err == nil {
		t.Fatal("wrong settlement")
	}
}
