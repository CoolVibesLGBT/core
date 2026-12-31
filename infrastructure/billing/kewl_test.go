package billing

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestKewlSignedDestinations(t *testing.T) {
	t.Setenv("KEWL_DEPOSITS_ENABLED", "false")
	if NewKewlFromEnv() != nil {
		t.Fatal("deposits enabled by default")
	}
	var origin string
	walletID, paymentID, owner := uuid.New(), uuid.New(), uuid.New()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mac := hmac.New(sha256.New, []byte("test-secret"))
		mac.Write([]byte("POST\n" + r.URL.Path + "\n" + r.Header.Get("X-Gateway-Timestamp") + "\n"))
		mac.Write(body)
		if r.Method != "POST" || r.Header.Get("X-API-Key") != "test-key" || r.Header.Get("X-API-Secret") != "test-secret" ||
			r.Header.Get("X-Gateway-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
			t.Error("invalid authentication")
		}
		var payload map[string]any
		if json.Unmarshal(body, &payload) != nil || payload["user_id"] == owner.String() || payload["user_id"] == nil {
			t.Error("invalid customer binding")
		}
		data := map[string]any{"wallet_id": walletID}
		switch r.URL.Path {
		case "/api/v1/payment/static-address":
			if payload["token"] != "0xabc" || payload["chain_id"] != float64(1) || payload["symbol"] != "TOKEN" {
				t.Error(payload)
			}
			data["user_id"], data["chain"], data["chain_id"], data["symbol"], data["token"], data["address"] = payload["user_id"], "ethereum", 1, "TOKEN", "0xabc", "0x1234567890"
		case "/api/v1/payment/create":
			if payload["settlement_policy"] != "single" || payload["order_id"] != r.Header.Get("Idempotency-Key") || payload["currency"] != "USD" || payload["success_url"] != "https://app.example/wallet" {
				t.Error(payload)
			}
			data["payment_id"], data["order_id"], data["amount"], data["currency"], data["status"] = paymentID, payload["order_id"], payload["amount"], "USD", "pending"
			data["checkout_url"] = origin + "/checkout/test"
			data["expires_at"] = time.Now().Add(time.Hour)
			if payload["amount"] == "3" {
				data["checkout_url"] = "https://other.example/checkout/other"
			}
			if payload["amount"] == "4" {
				data["order_id"] = uuid.New()
			}
			if payload["amount"] == "5" {
				data["expires_at"] = time.Now().Add(-time.Hour)
			}
		default:
			t.Error(r.URL.Path)
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "ok", "data": data})
	}))
	defer server.Close()
	origin = server.URL
	for name, value := range map[string]string{
		"DEPOSITS_ENABLED": "true", "BASE_URL": origin, "WEB_ORIGIN": "https://app.example", "API_KEY": "test-key", "API_SECRET": "test-secret", "WEBHOOK_SECRET": "signature",
		"MERCHANT_ID": uuid.NewString(), "DOMAIN_ID": uuid.NewString(), "CURRENCY": "USD", "UNITS_PER_CURRENCY": "7",
		"ASSET": "TOKEN", "UNITS_PER_ASSET": "2", "DECIMALS": "6", "CHAIN_ID": "1", "TOKEN": "0xabc",
	} {
		t.Setenv("KEWL_"+name, value)
	}
	g := NewKewlFromEnv()
	if g == nil {
		t.Fatal("configuration rejected")
	}
	g.client.Transport = server.Client().Transport
	d, res, err := g.Create(t.Context(), owner, "address", "", "")
	if err != nil || res.Address != "0x1234567890" || d.Units != 2 || d.PaymentID != nil || d.UserID != owner || d.WalletID != walletID || d.Decimals != 6 {
		t.Fatal(err, res, d)
	}
	key := uuid.NewString()
	first, res, err := g.Create(t.Context(), owner, "checkout", "2.50", key)
	if err != nil || res.URL != origin+"/checkout/test" || first.PaymentID == nil || *first.PaymentID != paymentID || first.Amount.String() != "2.5" || first.Units != 7 {
		t.Fatal(err, first, res)
	}
	retry, _, err := g.Create(t.Context(), owner, "checkout", "2.5", key)
	if err != nil || retry.ID != first.ID {
		t.Fatal("unstable order id")
	}
	peer, _, err := g.Create(t.Context(), uuid.New(), "checkout", "2.5", key)
	if err != nil || peer.ID == first.ID || peer.Customer == first.Customer {
		t.Fatal("identity collision")
	}
	for _, amount := range []string{"3", "4", "5", "0", "-1", "1e4", "1.234", "99999999999999999999"} {
		if _, _, err := g.Create(t.Context(), owner, "checkout", amount, key); err == nil {
			t.Errorf("accepted %s", amount)
		}
	}
	t.Setenv("KEWL_WEBHOOK_SECRET", "")
	if NewKewlFromEnv() != nil {
		t.Fatal("issued wallet without webhook verification")
	}
}
