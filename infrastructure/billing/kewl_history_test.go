package billing

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func TestKewlHistory(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("X-API-Key") != "key" || r.Header.Get("X-API-Secret") != "" || r.URL.Query().Get("limit") != "50" {
			t.Error("history request")
		}
		switch r.URL.Path {
		case "/api/v1/payout/history":
			_, _ = fmt.Fprintf(w, `{"result":"ok","data":{"payouts":[{"payout_id":"%s"}],"total":1,"page":1,"limit":50}}`, uuid.New())
		case "/api/v1/payment/history":
			_, _ = fmt.Fprint(w, `{"result":"ok","data":{"payments":[],"total":0,"page":1,"limit":50}}`)
		case "/api/v1/webhook/deliveries":
			_, _ = fmt.Fprint(w, `{"result":"ok","data":{"total":0,"page":1,"limit":50}}`)
		default:
			t.Error("unexpected path")
		}
	}))
	defer server.Close()
	g := Kewl{client: server.Client(), merchant: uuid.New(), key: "key", secret: "unused"}
	g.options.Origin = server.URL
	h, err := g.History(t.Context(), "payouts", 1)
	if err != nil || len(h.Payouts) != 1 || h.Payouts[0].MerchantID != g.merchant {
		t.Fatal(err)
	}
	if _, err := g.History(t.Context(), "payments", 1); err != nil {
		t.Fatal(err)
	}
	if _, err := g.History(t.Context(), "payments", 2); err == nil {
		t.Fatal("wrong page")
	}
	if _, err := g.History(t.Context(), "deliveries", 1); err == nil {
		t.Fatal("missing delivery array")
	}
}
