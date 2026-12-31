package billing

import (
	"core/models/payment"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/google/uuid"
)

func TestKewlPayoutContract(t *testing.T) {
	domain, merchant, payoutID := uuid.New(), uuid.New(), uuid.New()
	const address = "0x1111111111111111111111111111111111111111"
	const token = "0x2222222222222222222222222222222222222222"
	var key string
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-API-Key") != "test-key" {
			t.Error("missing API key")
		}
		data := map[string]any{
			"payout_id": payoutID, "domain_id": domain, "idempotency_key": key, "chain": "ethereum", "symbol": "USDT",
			"amount_raw": "1111111", "decimals": 6, "token_address": token, "to_address": address, "status": "pending",
		}
		switch r.Method + " " + r.URL.Path {
		case "POST /api/v1/payout/create":
			body, _ := io.ReadAll(r.Body)
			mac := hmac.New(sha256.New, []byte("test-secret"))
			mac.Write([]byte("POST\n/api/v1/payout/create\n" + r.Header.Get("X-Gateway-Timestamp") + "\n"))
			mac.Write(body)
			if r.Header.Get("Idempotency-Key") != key || r.Header.Get("X-API-Secret") != "test-secret" ||
				r.Header.Get("X-Gateway-Signature") != "sha256="+hex.EncodeToString(mac.Sum(nil)) {
				t.Error("missing or incorrect signed headers")
			}
			var fields map[string]string
			if json.Unmarshal(body, &fields) != nil || fields["chain"] != "ethereum" || fields["token_address"] != token ||
				fields["to_address"] != address || fields["symbol"] != "USDT" {
				t.Error("wrong payout request", fields)
			}
			switch fields["amount"] {
			case "1.111111":
				w.WriteHeader(201)
			case "2":
				w.WriteHeader(400)
				_, _ = io.WriteString(w, `{"result":"error","message":"outbound policy rejects transfer: emergency freeze active"}`)
				return
			case "3":
				w.WriteHeader(503)
				_, _ = io.WriteString(w, `{"result":"error"}`)
				return
			case "4":
				data["to_address"] = "different"
			default:
				t.Error("wrong transfer amount")
			}
		case "GET /api/v1/payout/info":
			if r.URL.Query().Get("payout_id") != payoutID.String() {
				t.Error("wrong lookup")
			}
			data["status"], data["tx_hash"], data["finalized_at"] = "finalized", "settlement", "2026-12-30T16:00:00Z"
		default:
			t.Error("unexpected endpoint")
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"result": "ok", "data": data})
	}))
	defer server.Close()
	for name, value := range map[string]string{
		"KEWL_DEPOSITS_ENABLED": "false", "KEWL_WITHDRAWALS_ENABLED": "false", "KEWL_BASE_URL": server.URL, "KEWL_API_KEY": "test-key", "KEWL_API_SECRET": "test-secret",
		"KEWL_WEBHOOK_SECRET": "secret", "KEWL_MERCHANT_ID": merchant.String(), "KEWL_DOMAIN_ID": domain.String(),
		"KEWL_ASSET": "USDT", "KEWL_CHAIN_ID": "1", "KEWL_TOKEN": token, "KEWL_DECIMALS": "6", "KEWL_UNITS_PER_ASSET": "100",
	} {
		t.Setenv(name, value)
	}
	if NewKewlPayoutFromEnv() != nil {
		t.Fatal("payout flag ignored")
	}
	t.Setenv("KEWL_WITHDRAWALS_ENABLED", "true")
	g := NewKewlPayoutFromEnv()
	if g == nil || NewKewlFromEnv() != nil {
		t.Fatal("payout configuration should be independent")
	}
	g.client.Transport = server.Client().Transport
	cfg := g.WithdrawalConfig()
	create := func(amount string) payment.GatewayWithdrawal {
		job, err := cfg.NewWithdrawal(uuid.New(), address, amount, uuid.NewString(), cfg.Terms.Quote)
		if err != nil {
			t.Fatal(err)
		}
		job.Attempts = 1
		key = job.Key()
		return job
	}
	job := create("1.111111")
	r, denied, err := g.SyncPayout(t.Context(), job)
	if err != nil || denied || r.ID != payoutID || r.Status != "pending" || job.Amount.String() != "111.1111" {
		t.Fatal(r, err)
	}
	job.PayoutID = &payoutID
	r, _, err = g.SyncPayout(t.Context(), job)
	if err != nil || job.NextStatus(r) != "finalized" {
		t.Fatal(r, err)
	}
	bad := create("2")
	if _, denied, err := g.SyncPayout(t.Context(), bad); err != nil || !denied {
		t.Fatal("gateway freeze was not handled as a definitive first-attempt refusal")
	}
	bad.Attempts = 2
	if _, denied, err := g.SyncPayout(t.Context(), bad); err == nil || denied {
		t.Fatal("unsafe release after ambiguous creation")
	}
	for _, amount := range []string{"3", "4"} {
		if _, denied, err := g.SyncPayout(t.Context(), create(amount)); err == nil || denied {
			t.Fatal("unverified result accepted")
		}
	}
}
