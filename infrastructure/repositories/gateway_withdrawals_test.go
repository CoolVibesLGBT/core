package repositories

import (
	"context"
	"core/application/usecases"
	"core/constants"
	"core/models"
	"core/models/payment"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
)

type payoutFixture struct {
	cfg     payment.WithdrawalConfig
	calls   atomic.Int64
	timeout bool
}

func (p *payoutFixture) WithdrawalConfig() payment.WithdrawalConfig { return p.cfg }
func (p *payoutFixture) SyncPayout(_ context.Context, w payment.GatewayWithdrawal) (payment.PayoutReceipt, bool, error) {
	p.calls.Add(1)
	if p.timeout {
		return payment.PayoutReceipt{}, false, context.DeadlineExceeded
	}
	return payment.PayoutReceipt{ID: uuid.New(), MerchantID: w.MerchantID, DomainID: w.DomainID, Key: w.Key(), Status: "pending",
		Chain: w.Terms.Chain, Symbol: w.Terms.Asset, Token: w.Terms.Token, Decimals: w.Terms.Decimals, Address: w.Address, Raw: w.AmountRaw}, false, nil
}

func TestGatewayWithdrawalIntegration(t *testing.T) {
	ctx := t.Context()
	db := socialGraphIntegrationDB(t)
	if err := db.AutoMigrate(&payment.GatewayCredit{}, &payment.GatewayEvent{}, &payment.GatewayWithdrawal{}); err != nil {
		t.Fatal(err)
	}
	owner, peer := privatePhotoTestUsers(t, db)
	if err := db.Model(&models.User{}).Where("id = ?", owner.ID).Updates(map[string]any{"balance": "10", "withdrawable_balance": "10"}).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	var pushes atomic.Int64
	repo.SetWalletPublisher(func(id int64) {
		if id != owner.PublicID {
			t.Error("wrong wallet recipient")
		}
		pushes.Add(1)
	})
	provider := &payoutFixture{cfg: payment.WithdrawalConfig{
		MerchantID: uuid.New(), DomainID: uuid.New(), Terms: payment.WithdrawalTerms{Chain: "ethereum", ChainID: 1, Asset: "TOKEN", Token: "0xabc", Decimals: 6, Units: 2, Quote: "active"},
	}}
	service := usecases.NewPaymentService(repo, nil, nil, nil).WithWithdrawals(provider, repo)
	const address = "0x1111111111111111111111111111111111111111"
	auth := testWalletGuard(t, repo, owner.ID, address, provider.cfg)
	request := func(key, amount string) (payment.GatewayWithdrawal, error) {
		proof, err := auth(key, amount)
		if err != nil {
			return payment.GatewayWithdrawal{}, err
		}
		return service.Withdraw(ctx, owner.ID, address, amount, key, "active", proof)
	}
	check := func(want string, count int) {
		t.Helper()
		page, err := repo.Transactions(ctx, owner.ID, nil, 30)
		if err != nil || page.Balance.String() != want || page.Withdrawable.String() != want || len(page.Entries) != count {
			t.Fatalf("wanted balance %s with %d rows, got %+v, %v", want, count, page, err)
		}
		other, err := repo.Transactions(ctx, peer.ID, nil, 30)
		if err != nil || len(other.Entries) > 0 || !other.Balance.IsZero() {
			t.Error("cross-account payout")
		}
	}
	for _, value := range []string{"-1", "0", "1e2", "0.0000001", "99999999999999999999"} {
		if _, err := request(uuid.NewString(), value); !errors.Is(err, constants.ErrInvalidInput) {
			t.Fatalf("accepted %s: %v", value, err)
		}
	}
	if _, err := service.Withdraw(ctx, owner.ID, address, "1", uuid.NewString(), "stale", payment.WalletProof{}); !errors.Is(err, constants.ErrBillingConflict) {
		t.Fatal("stale terms")
	}
	if _, err := request(uuid.NewString(), "5.01"); !errors.Is(err, constants.ErrInsufficientBalance) {
		t.Fatalf("insufficient %v", err)
	}
	check("10", 0)
	if provider.calls.Load() != 0 {
		t.Fatal("payout dispatched before reservation")
	}
	key := uuid.NewString()
	var wg sync.WaitGroup
	for range 6 {
		wg.Go(func() {
			if _, err := request(key, "3.000001"); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	w, err := request(key, "3.000001")
	if err != nil || w.PayoutID == nil || w.Status != "pending" || provider.calls.Load() != 1 || pushes.Load() != 2 {
		t.Fatalf("initial payout %+v %v", w, err)
	}
	if _, err := request(key, "1"); !errors.Is(err, constants.ErrBillingConflict) {
		t.Fatalf("key reused: %v", err)
	}
	check("3.999998", 1)
	const secret = "payout-fixture"
	events := usecases.NewGatewayEventService(repo, secret)
	deliver := func(job payment.GatewayWithdrawal, event, status, hash, final, raw string) error {
		body, err := json.Marshal(map[string]any{
			"event_id": uuid.NewString(), "event_type": "payout." + event + ".v1", "event_version": "v1",
			"domain_id": job.DomainID, "merchant_id": job.MerchantID, "resource_type": "payout", "resource_id": job.PayoutID,
			"entity_type": "payout", "entity_id": job.PayoutID, "idempotency_key": job.Key(), "resource_status": status, "status": status,
			"chain": job.Terms.Chain, "token": job.Terms.Token, "symbol": job.Terms.Asset, "decimals": job.Terms.Decimals,
			"to_address": job.Address, "amount_raw": raw, "tx_hash": hash, "finalized_at": final,
		})
		if err != nil {
			return err
		}
		ts := strconv.FormatInt(time.Now().Unix(), 10)
		mac := hmac.New(sha256.New, []byte(secret))
		mac.Write([]byte(ts))
		mac.Write(body)
		return events.Receive(ctx, body, ts, "sha256="+hex.EncodeToString(mac.Sum(nil)))
	}
	if err := deliver(w, "rejected", "rejected", "", "", "1"); err != nil {
		t.Fatal(err)
	}
	check("3.999998", 1)
	for range 5 {
		wg.Go(func() {
			if err := deliver(w, "rejected", "rejected", "", "", w.AmountRaw); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	check("10", 2)
	if pushes.Load() != 3 {
		t.Fatal("duplicate release notification")
	}
	page, _ := repo.Transactions(ctx, owner.ID, nil, 30)
	for _, e := range page.Entries {
		if e.Kind == "withdrawal" && (e.Status != "rejected" || e.Incoming) || e.Kind == "withdrawal_return" && !e.Incoming {
			t.Fatal("incorrect history")
		}
	}
	var winners atomic.Int64
	jobs := make(chan payment.GatewayWithdrawal, 2)
	for range 2 {
		wg.Go(func() {
			job, err := request(uuid.NewString(), "4")
			if err == nil {
				winners.Add(1)
				jobs <- job
			} else if !errors.Is(err, constants.ErrInsufficientBalance) && !errors.Is(err, payment.WalletRefusal("expired")) {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatal("same available balance used twice")
	}
	success := <-jobs
	check("2", 3)
	for _, step := range []struct{ event, status, hash, final string }{
		{"broadcast", "processing", "tx", ""}, {"failed", "failed", "tx", ""},
		{"finalized", "finalized", "tx", time.Now().UTC().Format(time.RFC3339)}, {"rejected", "rejected", "", ""},
	} {
		if err := deliver(success, step.event, step.status, step.hash, step.final, success.AmountRaw); err != nil {
			t.Fatal(err)
		}
		check("2", 3)
	}
	page, _ = repo.Transactions(ctx, owner.ID, nil, 30)
	if page.Entries[0].Status != "finalized" {
		t.Fatalf("finality lost %+v", page)
	}
	provider.timeout = true
	held, err := request(uuid.NewString(), "1")
	if err != nil || held.Status != "review" || held.PayoutID != nil {
		t.Fatal(held, err)
	}
	check("0", 4)
	if err := db.Model(&held).UpdateColumn("next_check_at", time.Now().Add(-time.Minute)).Error; err != nil {
		t.Fatal(err)
	}
	retry, ok, err := repo.ClaimWithdrawal(ctx, provider.cfg)
	if err != nil || !ok || retry.Key() != held.Key() || retry.Attempts != 2 {
		t.Fatal("retry identity changed", retry, err)
	}
	provider.timeout = false
	receipt, _, _ := provider.SyncPayout(ctx, retry)
	receipt.Status = "failed"
	result, err := repo.RecordWithdrawal(ctx, retry, receipt, false)
	if err != nil || result.Status != "failed" {
		t.Fatal(result, err)
	}
	check("2", 5)

	// A processing observation can precede the transaction hash. Neither
	// webhook redelivery nor polling can turn uncertainty into a reversal.
	approved, err := request(uuid.NewString(), "1")
	if err != nil || approved.PayoutID == nil {
		t.Fatal(approved, err)
	}
	check("0", 6)
	report, _, _ := provider.SyncPayout(ctx, approved)
	report.ID = *approved.PayoutID
	report.Status = "processing"
	approved, err = repo.RecordWithdrawal(ctx, approved, report, false)
	if err != nil || approved.Status != "processing" {
		t.Fatal(approved, err)
	}
	if err := deliver(approved, "failed", "failed", "", "", approved.AmountRaw); err != nil {
		t.Fatal(err)
	}
	afterReview := pushes.Load()
	for _, observation := range []struct{ status, hash, final string }{
		{"failed", "", ""}, {"failed", "", ""}, {"pending", "", ""},
		{"rejected", "", ""}, {"failed", "", "2026-12-31T10:00:00Z"},
		{"failed", "transfer", "invalid"}, {"failed", "transfer", ""},
	} {
		report.Status, report.TxHash, report.FinalizedAt = observation.status, observation.hash, observation.final
		approved, err = repo.RecordWithdrawal(ctx, approved, report, false)
		if err != nil || approved.Status != "review" || approved.ReturnID != nil || pushes.Load() != afterReview {
			t.Fatalf("review changed without conclusive evidence: %+v, %v", approved, err)
		}
		check("0", 6)
	}
	report.FinalizedAt = time.Now().UTC().Format(time.RFC3339Nano)
	for range 2 {
		approved, err = repo.RecordWithdrawal(ctx, approved, report, false)
		if err != nil || approved.Status != "failed" || approved.ReturnID == nil {
			t.Fatal(approved, err)
		}
		check("2", 7)
	}
	if pushes.Load() != afterReview+1 {
		t.Fatal("expected exactly one confirmed reversal")
	}
}
