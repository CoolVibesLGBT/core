package repositories

import (
	"context"
	"core/constants"
	"core/models/payment"
	"errors"
	"log"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type FinanceHistory interface {
	WithdrawalConfig() payment.WithdrawalConfig
	History(context.Context, string, int) (payment.GatewayHistory, error)
}

type WalletReconciler struct {
	Store             *PaymentRepository
	Source            FinanceHistory
	Deposits, Payouts bool
}

func (r *WalletReconciler) Run(ctx context.Context) {
	timer := time.NewTicker(time.Minute)
	defer timer.Stop()
	for {
		if err := r.Check(ctx); err != nil && ctx.Err() == nil {
			log.Print("wallet reconciliation incomplete; check history access and wallet alerts")
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

type financialCheck struct {
	store    *PaymentRepository
	db       *gorm.DB
	cfg      payment.WithdrawalConfig
	cutoff   time.Time
	findings int
}

func (r *WalletReconciler) Check(ctx context.Context) error {
	cfg := r.Source.WithdrawalConfig()
	now := time.Now().UTC()
	// Atomic lease across replicas, longer than the combined network/DB budget.
	db := r.Store.db.WithContext(ctx)
	row := payment.WalletReconciliation{DomainID: cfg.DomainID, NextRun: now}
	if err := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
		return err
	}
	lease := now.Add(5 * time.Minute)
	result := db.Model(&row).Where("next_run <= ?", now).UpdateColumns(map[string]any{"next_run": lease, "complete": false})
	if result.Error != nil || result.RowsAffected == 0 {
		return result.Error
	}
	timed, cancel := context.WithTimeout(ctx, 4*time.Minute)
	defer cancel()
	check := financialCheck{store: r.Store, db: db.WithContext(timed), cfg: cfg, cutoff: now.Add(-5 * time.Minute)}
	var failure error
	for _, kind := range []string{"payouts", "payments", "deliveries"} {
		if kind == "payouts" && !r.Payouts || kind != "payouts" && !r.Deposits {
			continue
		}
		if err := check.scan(timed, r.Source, kind); err != nil {
			failure = errors.Join(failure, err, walletAlert(db, uuid.Nil, "history_unavailable", kind))
		}
	}
	result = db.Model(&row).Where("next_run = ?", lease).UpdateColumns(map[string]any{"checked_at": time.Now().UTC(), "complete": failure == nil, "findings": check.findings})
	return errors.Join(failure, result.Error)
}
func (c *financialCheck) flag(kind string, owner, id uuid.UUID) error {
	c.findings++
	return walletAlert(c.db, owner, kind, id.String())
}

// A partial or shifting page set is never evidence of a missing payment.
func (c *financialCheck) scan(ctx context.Context, source FinanceHistory, kind string) error {
	seen := make(map[uuid.UUID]bool)
	events := make(map[string]bool)
	total := -1
	for page := 1; ; page++ {
		h, err := source.History(ctx, kind, page)
		if err != nil {
			return err
		}
		if h.Total == nil || h.Limit < 1 || h.Page != page || total >= 0 && total != *h.Total {
			return constants.ErrWalletHistorySizeInconsistent
		}
		total = *h.Total
		before := len(seen)
		switch kind {
		case "payments":
			for _, p := range h.Payments {
				if p.ID == uuid.Nil || seen[p.ID] {
					return constants.ErrWalletPaymentPageInvalid
				}
				seen[p.ID] = true
				if err := c.checkout(p); err != nil {
					return err
				}
			}
		case "payouts":
			for _, p := range h.Payouts {
				if p.ID == uuid.Nil || seen[p.ID] {
					return constants.ErrWalletPayoutPageInvalid
				}
				seen[p.ID] = true
				if err := c.payout(ctx, p); err != nil {
					return err
				}
			}
		case "deliveries":
			for _, d := range h.Deliveries {
				if d.ID == uuid.Nil || seen[d.ID] || d.Event == "" {
					return constants.ErrWalletDeliveryPageInvalid
				}
				seen[d.ID] = true
				events[d.Event] = true
				if err := c.delivery(d); err != nil {
					return err
				}
			}
		}
		if len(seen) == total {
			break
		}
		if len(seen) > total || len(seen)-before != h.Limit {
			return constants.ErrWalletHistoryIncomplete
		}
	}
	if kind == "payouts" {
		var jobs []payment.GatewayWithdrawal
		return c.db.Select("id,user_id,payout_id").Where("domain_id=? AND merchant_id=? AND created_at<? AND (payout_id IS NOT NULL OR status=?)", c.cfg.DomainID, c.cfg.MerchantID, c.cutoff, payment.WithdrawalReview).FindInBatches(&jobs, 250, func(_ *gorm.DB, _ int) error {
			for _, w := range jobs {
				if w.PayoutID == nil || !seen[*w.PayoutID] {
					if err := c.flag("payout_missing", w.UserID, w.ID); err != nil {
						return err
					}
				}
			}
			return nil
		}).Error
	}
	var credits []payment.GatewayCredit
	return c.db.Where("domain_id=? AND created_at<?", c.cfg.DomainID, c.cutoff).FindInBatches(&credits, 250, func(_ *gorm.DB, _ int) error {
		for _, credit := range credits {
			if kind == "deliveries" && !events[credit.EventID] {
				if err := c.flag("delivery_missing", credit.UserID, credit.ID); err != nil {
					return err
				}
			}
			if kind == "payments" && !seen[credit.SourceID] {
				var count int64
				if err := c.db.Model(&payment.GatewayDestination{}).Where("id=? AND payment_id IS NULL AND domain_id=? AND merchant_id=?", credit.DestinationID, c.cfg.DomainID, c.cfg.MerchantID).Count(&count).Error; err != nil {
					return err
				}
				if count == 0 {
					if err := c.flag("payment_missing", credit.UserID, credit.ID); err != nil {
						return err
					}
				}
			}
		}
		return nil
	}).Error
}

func (c *financialCheck) payout(ctx context.Context, p payment.PayoutReceipt) error {
	id, parseErr := uuid.Parse(strings.TrimPrefix(p.Key, "cv-payout-"))
	if parseErr != nil {
		return c.flag("unknown_payout", uuid.Nil, p.ID)
	}
	var w payment.GatewayWithdrawal
	err := c.db.Where("domain_id=? AND merchant_id=? AND id=?", c.cfg.DomainID, c.cfg.MerchantID, id).Take(&w).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.flag("unknown_payout", uuid.Nil, p.ID)
	}
	if err != nil {
		return err
	}
	if !w.Matches(p) || w.Closed() && w.Status != p.Status {
		return c.flag("payout_mismatch", w.UserID, w.ID)
	}
	if w.Closed() {
		return nil
	}
	// Same proof and locked transition as live polling. Never create a payout.
	w, err = c.store.RecordWithdrawal(ctx, w, p, false)
	if err != nil {
		return err
	}
	if w.Status == payment.WithdrawalReview || w.Closed() && w.Status != p.Status {
		return c.flag("payout_mismatch", w.UserID, w.ID)
	}
	return nil
}

func (c *financialCheck) checkout(p payment.PaymentHistory) error {
	var d payment.GatewayDestination
	err := c.db.Where("domain_id=? AND merchant_id=? AND payment_id=?", c.cfg.DomainID, c.cfg.MerchantID, p.ID).Take(&d).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if p.Status == "paid" {
			return c.flag("unknown_payment", uuid.Nil, p.ID)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if d.ID.String() != p.Order || d.Customer != p.Customer || d.Currency != p.Currency || d.Amount.String() != p.Amount {
		return c.flag("payment_terms", d.UserID, p.ID)
	}
	var credit payment.GatewayCredit
	err = c.db.Where("domain_id=? AND source_id=?", d.DomainID, p.ID).Take(&credit).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		paid, _ := time.Parse(time.RFC3339Nano, p.PaidAt)
		if p.Status == "paid" && paid.Before(c.cutoff) {
			return c.flag("credit_missing", d.UserID, p.ID)
		}
		return nil
	}
	if err != nil {
		return err
	}
	if !p.PaidExactly() || credit.DestinationID != d.ID || credit.UserID != d.UserID || !credit.Amount.Equal(d.Amount.Mul(decimal.NewFromInt(d.Units))) {
		return c.flag("payment_mismatch", d.UserID, p.ID)
	}
	return nil
}

func (c *financialCheck) delivery(d payment.DeliveryHistory) error {
	switch d.Kind {
	case "deposit.finalized.v1", "payment_succeeded", "payment.succeeded.v1", "transaction.detected.v1", "native_transfer", "token_transfer", "internal_transfer", "utxo_transfer", "sol_transfer", "spl_transfer":
	default:
		return nil
	}
	var event payment.GatewayEvent
	err := c.db.Where("domain_id=? AND merchant_id=? AND event_id=? AND event_type=?", c.cfg.DomainID, c.cfg.MerchantID, d.Event, d.Kind).Take(&event).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if d.Status == "dead_letter" || d.Created.Before(c.cutoff) {
			return c.flag("event_missing", uuid.Nil, d.ID)
		}
		return nil
	}
	if err != nil {
		return err
	}
	receipt, ok := event.Receipt()
	if !ok {
		if d.Kind == "deposit.finalized.v1" || strings.HasPrefix(d.Kind, "payment") {
			return c.flag("receipt_invalid", uuid.Nil, d.ID)
		}
		return nil
	}
	var dest payment.GatewayDestination
	err = c.db.Where("domain_id=? AND merchant_id=? AND wallet_id=?", c.cfg.DomainID, c.cfg.MerchantID, receipt.WalletID).Take(&dest).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.flag("destination_missing", uuid.Nil, d.ID)
	}
	if err != nil {
		return err
	}
	if dest.PaymentID != nil && !strings.HasPrefix(d.Kind, "payment") {
		return nil
	}
	expected, ok := dest.Credit(event, receipt)
	if !ok {
		return c.flag("receipt_mismatch", dest.UserID, d.ID)
	}
	var credit payment.GatewayCredit
	err = c.db.Where("domain_id=? AND transfer=?", dest.DomainID, expected.Transfer).Take(&credit).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return c.flag("credit_missing", dest.UserID, d.ID)
	}
	if err != nil {
		return err
	}
	if credit.UserID != dest.UserID || credit.DestinationID != dest.ID || !credit.Amount.Equal(expected.Amount) {
		return c.flag("credit_mismatch", dest.UserID, credit.ID)
	}
	return nil
}
