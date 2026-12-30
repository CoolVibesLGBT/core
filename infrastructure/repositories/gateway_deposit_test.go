package repositories

import (
	"context"
	"core/application/usecases"
	"core/models/payment"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func TestGatewayDepositsIntegration(t *testing.T) {
	db := socialGraphIntegrationDB(t)
	if err := db.AutoMigrate(&payment.GatewayEvent{}, &payment.GatewayDestination{}, &payment.GatewayCredit{}, &payment.GatewayWithdrawal{}); err != nil {
		t.Fatal(err)
	}
	owner, peer := privatePhotoTestUsers(t, db)
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	var pushes atomic.Int32
	repo.SetWalletPublisher(func(id int64) {
		if id != owner.PublicID {
			t.Errorf("wrong socket recipient")
		}
		pushes.Add(1)
	})
	const secret = "test-secret"
	service := usecases.NewGatewayEventService(repo, secret)
	deliver := func(fields map[string]any) error {
		body, err := json.Marshal(fields)
		if err != nil {
			return err
		}
		timestamp := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(timestamp))
		mac.Write(body)
		return service.Receive(context.Background(), body, timestamp, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	addr := payment.GatewayDestination{ID: uuid.New(), UserID: owner.ID, Customer: "account", MerchantID: uuid.New(), DomainID: uuid.New(), WalletID: uuid.New(), Units: 2, Currency: "TOKEN", Decimals: 6, ChainID: 1, Address: "address01", Token: "0xabc"}
	pid := uuid.New()
	order := payment.GatewayDestination{ID: uuid.New(), UserID: owner.ID, Customer: addr.Customer, MerchantID: addr.MerchantID, DomainID: addr.DomainID, WalletID: uuid.New(), PaymentID: &pid, Amount: decimal.RequireFromString("2.51"), Currency: "USD", Units: 10}
	for _, d := range []payment.GatewayDestination{addr, order, addr, order} {
		if err := repo.SaveDestination(t.Context(), d); err != nil {
			t.Fatal(err)
		}
	}
	changed := addr
	changed.UserID = peer.ID
	if repo.SaveDestination(t.Context(), changed) == nil {
		t.Fatal("wallet reassigned")
	}
	event := func(d payment.GatewayDestination, kind string) map[string]any {
		return map[string]any{"event_id": uuid.NewString(), "event_version": "v1", "event_type": kind, "merchant_id": d.MerchantID, "domain_id": d.DomainID, "wallet_id": d.WalletID, "user_id": d.Customer}
	}
	charge := event(order, "payment_succeeded")
	charge["payment_id"], charge["order_id"], charge["status"] = pid, order.ID, "paid"
	charge["payment_outcome"], charge["expected_amount_raw"], charge["matched_amount_raw"] = "exact", "100", "100"
	charge["amount"], charge["currency"], charge["tx_unique_hash"] = "2.51", "USD", "1-chargetx-0"
	transfer := event(addr, "deposit.finalized.v1")
	transfer["resource_type"], transfer["resource_id"], transfer["resource_status"] = "deposit", uuid.New(), "finalized"
	transfer["tx_unique_hash"], transfer["amount_raw"], transfer["chain_id"], transfer["symbol"], transfer["token"] = "1-tx-0", "1050001", 1, "TOKEN", "0xABC"
	transfer["confirmations"], transfer["confirmations_required"] = 10, 10
	check := func(expected string, n int) {
		t.Helper()
		page, err := repo.Transactions(t.Context(), owner.ID, nil, 10)
		if err != nil || page.Balance.String() != expected || page.Withdrawable.String() != expected || len(page.Entries) != n || int(pushes.Load()) != n {
			t.Fatalf("wallet %+v err %v, signals %v", page, err, pushes.Load())
		}
		for _, entry := range page.Entries {
			if entry.Kind != "deposit" || !entry.Incoming {
				t.Fatal(entry)
			}
		}
		other, err := repo.Transactions(t.Context(), peer.ID, nil, 10)
		if err != nil || !other.Balance.IsZero() || len(other.Entries) > 0 {
			t.Fatal("peer wallet changed")
		}
	}
	mismatch := func(e map[string]any, fields map[string]any) {
		t.Helper()
		for k, v := range fields {
			orig := e[k]
			e[k] = v
			e["event_id"] = uuid.NewString()
			if err := deliver(e); err != nil {
				t.Fatal(err)
			}
			e[k] = orig
		}
		e["event_id"] = uuid.NewString()
	}
	mismatch(charge, map[string]any{"domain_id": uuid.New(), "merchant_id": uuid.New(), "wallet_id": uuid.New(), "payment_id": uuid.New(), "order_id": "other", "event_type": "payment_failed", "status": "pending", "payment_outcome": "underpaid", "amount": "3", "currency": "EUR", "user_id": "other", "matched_amount_raw": "99"})
	mismatch(transfer, map[string]any{"event_type": "deposit.detected.v1", "confirmations": 9, "chain_id": 2, "symbol": "ABC", "token": "0xBAD", "amount_raw": "1e500000", "resource_status": "pending"})
	check("0", 0)
	var wg sync.WaitGroup
	for range 6 {
		for _, payload := range []map[string]any{charge, transfer} {
			wg.Go(func() {
				if err := deliver(payload); err != nil {
					t.Error(err)
				}
			})
		}
	}
	wg.Wait()
	check("27.200002", 2)
	// Both histories should balance without manufacturing any new credits.
	migrateWalletControls(t, db)
	history := historyFixture{cfg: payment.WithdrawalConfig{DomainID: addr.DomainID, MerchantID: addr.MerchantID}, pages: map[string][]payment.GatewayHistory{
		"payments":   {{Payments: []payment.PaymentHistory{{ID: pid, Order: order.ID.String(), Customer: order.Customer, Amount: "2.51", Currency: "USD", Status: "paid", Outcome: "exact", Expected: "100", Matched: "100"}}}},
		"deliveries": {{Deliveries: []payment.DeliveryHistory{{ID: uuid.New(), Event: charge["event_id"].(string), Kind: "payment_succeeded", Status: "succeeded"}}}, {Deliveries: []payment.DeliveryHistory{{ID: uuid.New(), Event: transfer["event_id"].(string), Kind: "deposit.finalized.v1", Status: "succeeded"}}}},
	}}
	if err := db.Model(&payment.GatewayCredit{}).Where("domain_id=?", addr.DomainID).UpdateColumn("created_at", time.Now().Add(-time.Hour)).Error; err != nil {
		t.Fatal(err)
	}
	worker := WalletReconciler{Store: repo, Source: &history, Deposits: true}
	if err := worker.Check(t.Context()); err != nil {
		t.Fatal(err)
	}
	var report payment.WalletReconciliation
	if err := db.First(&report, "domain_id=?", addr.DomainID).Error; err != nil || !report.Complete || report.Findings != 0 {
		t.Fatalf("balanced settlement mismatch %+v %v", report, err)
	}
	check("27.200002", 2)
	legacy := event(addr, "token_transfer")
	legacy["event_id"], legacy["transaction_id"], legacy["to"], legacy["status"] = "1-tx-0:token_transfer", uuid.New(), addr.Address, "confirmed"
	legacy["amount_raw"], legacy["chain_id"], legacy["symbol"], legacy["token"], legacy["decimals"] = "1050001", 1, "TOKEN", addr.Token, 6
	if err := deliver(legacy); err != nil {
		t.Fatal(err)
	}
	charge["event_id"], charge["tx_unique_hash"] = uuid.NewString(), "1-other-1"
	if err := deliver(charge); err != nil {
		t.Fatal(err)
	}
	check("27.200002", 2)
	legacy["event_id"], legacy["transaction_id"] = "1-tx-1:token_transfer", uuid.New()
	if err := db.Exec("ALTER TABLE users ADD CONSTRAINT test_wallet_limit CHECK (balance < 28)").Error; err != nil {
		t.Fatal(err)
	}
	if err := deliver(legacy); err == nil {
		t.Fatal("expected rollback")
	}
	check("27.200002", 2)
	if err := db.Exec("ALTER TABLE users DROP CONSTRAINT test_wallet_limit").Error; err != nil {
		t.Fatal(err)
	}
	if err := deliver(legacy); err != nil {
		t.Fatal(err)
	}
	check("29.300004", 3)
}
