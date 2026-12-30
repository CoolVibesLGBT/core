package repositories

import (
	"context"
	"core/models"
	"core/models/payment"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type historyFixture struct {
	cfg   payment.WithdrawalConfig
	pages map[string][]payment.GatewayHistory
	calls int
}

func (h *historyFixture) WithdrawalConfig() payment.WithdrawalConfig { return h.cfg }
func (h *historyFixture) History(_ context.Context, kind string, page int) (payment.GatewayHistory, error) {
	h.calls++
	pages := h.pages[kind]
	if len(pages) < page {
		return payment.GatewayHistory{}, errors.New("no page")
	}
	total := len(pages)
	data := pages[page-1]
	data.Total = &total
	data.Page = page
	data.Limit = 1
	return data, nil
}

func TestWalletReconciliationIntegration(t *testing.T) {
	ctx := t.Context()
	repo, owner, cfg := guardFixture(t)
	db := repo.db
	proof := testWalletGuard(t, repo, owner, guardAddress, cfg)
	key := uuid.NewString()
	p, err := proof(key, "10")
	if err != nil {
		t.Fatal(err)
	}
	w, _ := cfg.NewWithdrawal(owner, guardAddress, "10", key, cfg.Terms.Quote)
	job, created, err := repo.ReserveWithdrawal(ctx, w, p)
	if err != nil || !created {
		t.Fatal(err)
	}
	// The gateway accepted a request, but the first response never reached us.
	unresolved, err := repo.RecordWithdrawal(ctx, job, payment.PayoutReceipt{}, false)
	if err != nil || unresolved.Status != payment.WithdrawalReview {
		t.Fatalf("lost payout response: %v", err)
	}
	provider := payoutFixture{cfg: cfg}
	receipt, _, _ := provider.SyncPayout(ctx, job)
	receipt.Status = "rejected"
	other := receipt
	other.ID = uuid.New()
	other.Key = "external"
	pid := uuid.New()
	dest := payment.GatewayDestination{ID: uuid.New(), PaymentID: &pid, UserID: owner, MerchantID: cfg.MerchantID, DomainID: cfg.DomainID, WalletID: uuid.New(), Customer: "buyer", Currency: "USD", Units: 5, Amount: decimal.NewFromInt(2)}
	if err := repo.SaveDestination(ctx, dest); err != nil {
		t.Fatal(err)
	}
	history := historyFixture{cfg: cfg, pages: map[string][]payment.GatewayHistory{
		"payouts":    {{Payouts: []payment.PayoutReceipt{receipt}}, {Payouts: []payment.PayoutReceipt{other}}},
		"payments":   {{Payments: []payment.PaymentHistory{{ID: pid, Order: dest.ID.String(), Customer: dest.Customer, Amount: "2", Currency: "USD", Status: "paid"}}}},
		"deliveries": {{Deliveries: []payment.DeliveryHistory{{ID: uuid.New(), Event: "lost", Kind: "deposit.finalized.v1", Status: "dead_letter"}}}},
	}}
	worker := WalletReconciler{Store: repo, Source: &history, Deposits: true, Payouts: true}
	if err := worker.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if err := worker.Check(ctx); err != nil || history.calls != 4 {
		t.Fatal("lease/pagination", history.calls, err)
	}
	verify := func(complete bool) {
		t.Helper()
		var row payment.WalletReconciliation
		if err := db.First(&row, "domain_id=?", cfg.DomainID).Error; err != nil || row.Complete != complete || row.CheckedAt == nil || complete && row.Findings != 3 {
			t.Fatalf("run %+v %v", row, err)
		}
		var user models.User
		if err := db.First(&user, "id=?", owner).Error; err != nil || user.Balance.String() != "200" || user.WithdrawableBalance.String() != "90" {
			t.Fatal("invalid balance", err)
		}
		var resolved payment.GatewayWithdrawal
		if err := db.First(&resolved, "id=?", job.ID).Error; err != nil || resolved.ReturnID == nil || resolved.PayoutID == nil || *resolved.PayoutID != receipt.ID {
			t.Fatal("recovery failed", err)
		}
		if err := db.Model(&row).UpdateColumn("next_run", time.Now().Add(-time.Minute)).Error; err != nil {
			t.Fatal(err)
		}
	}
	verify(true)
	if err := worker.Check(ctx); err != nil {
		t.Fatal(err)
	}
	verify(true)
	delete(history.pages, "deliveries")
	if err := worker.Check(ctx); err == nil {
		t.Fatal("incomplete history treated as success")
	}
	verify(false)
	for _, kind := range []string{"unknown_payout", "credit_missing", "event_missing", "history_unavailable"} {
		var n int64
		if err := db.Model(&payment.WalletAlert{}).Where("kind=?", kind).Count(&n).Error; err != nil || n != 1 {
			t.Fatalf("missing or repeated alert %s: %d", kind, n)
		}
	}
}
