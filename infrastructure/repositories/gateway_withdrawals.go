package repositories

import (
	"context"
	"core/constants"
	"core/models"
	"core/models/payment"
	"errors"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const payoutLease = 30 * time.Second

func (r *PaymentRepository) publishBalance(id int64) {
	if id > 0 && r.publishWallet != nil {
		r.publishWallet(id)
	}
}

// Reserve the spendable balance and persist the exact request in one
// transaction. Only the creator may dispatch it before the lease expires.
func (r *PaymentRepository) ReserveWithdrawal(ctx context.Context, w payment.GatewayWithdrawal, proof payment.WalletProof) (payment.GatewayWithdrawal, bool, error) {
	var recipient int64
	created := false
	step, err := r.walletTx(ctx, w.UserID, func(a *guardTx) error {
		tx := a.db
		var existing payment.GatewayWithdrawal
		err := tx.Where("id = ? AND user_id = ?", w.ID, w.UserID).Take(&existing).Error
		if err == nil {
			if existing.Address != w.Address || existing.Terms != w.Terms || existing.AmountRaw != w.AmountRaw ||
				existing.DomainID != w.DomainID || existing.MerchantID != w.MerchantID {
				return constants.ErrBillingConflict
			}
			w = existing
			return nil
		}
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if err := a.authorize(w, proof); err != nil || a.step.State != "" {
			return err
		}
		var account models.User
		result := tx.Model(&account).Clauses(clause.Returning{Columns: []clause.Column{{Name: "public_id"}}}).
			Where("id = ? AND balance >= ? AND withdrawable_balance >= ?", w.UserID, w.Amount, w.Amount).
			UpdateColumns(map[string]any{"balance": gorm.Expr("balance - ?", w.Amount), "withdrawable_balance": gorm.Expr("withdrawable_balance - ?", w.Amount)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			a.step.State = "funds"
			return nil
		}
		next := a.now.Add(payoutLease)
		w.CashReserved, w.Attempts, w.NextCheckAt, w.CreatedAt = true, 1, &next, a.now
		if err := tx.Create(&w).Error; err != nil {
			return err
		}
		created, recipient = true, account.PublicID
		return nil
	})
	if err != nil {
		return w, false, err
	}
	if step.State == "funds" {
		return w, false, constants.ErrInsufficientBalance
	}
	if step.State != "" {
		return w, false, payment.WalletRefusal(step.State)
	}
	r.publishBalance(recipient)
	return w, created, nil
}

// Claim a due job without waiting for other replicas. Legacy holds may only be polled.
func (r *PaymentRepository) ClaimWithdrawal(ctx context.Context, cfg payment.WithdrawalConfig) (payment.GatewayWithdrawal, bool, error) {
	var w payment.GatewayWithdrawal
	now := time.Now().UTC()
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("domain_id = ? AND merchant_id = ? AND next_check_at <= ?", cfg.DomainID, cfg.MerchantID, now).
			Where("payout_id IS NOT NULL OR cash_reserved").Order("next_check_at").Take(&w).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		next := now.Add(payoutLease)
		w.Attempts++
		return tx.Model(&w).UpdateColumns(map[string]any{"next_check_at": next, "attempts": w.Attempts}).Error
	})
	return w, w.ID != uuid.Nil, err
}

func (r *PaymentRepository) RecordWithdrawal(ctx context.Context, job payment.GatewayWithdrawal, receipt payment.PayoutReceipt, denied bool) (payment.GatewayWithdrawal, error) {
	var w payment.GatewayWithdrawal
	var recipient int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var err error
		w, recipient, err = applyWithdrawal(tx, job.ID, receipt, job.Attempts, denied)
		return err
	})
	if err == nil {
		r.publishBalance(recipient)
	}
	return w, err
}

// Called under the same transaction as the signed event, or from an
// authenticated server-to-server response. A late response cannot undo a
// terminal event, release a hold twice or replace a bound payout.
func applyWithdrawal(tx *gorm.DB, id uuid.UUID, receipt payment.PayoutReceipt, attempt int, denied bool) (payment.GatewayWithdrawal, int64, error) {
	var w payment.GatewayWithdrawal
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("id = ?", id).Take(&w).Error
	if errors.Is(err, gorm.ErrRecordNotFound) && attempt == 0 {
		return w, 0, nil
	}
	if err != nil || w.Closed() || attempt != 0 && attempt != w.Attempts {
		return w, 0, err
	}
	before := w.Status
	now := time.Now().UTC()
	next := now.Add(time.Minute)
	switch {
	case receipt.ID != uuid.Nil:
		if !w.Matches(receipt) {
			return w, 0, nil
		}
		w.Status = w.NextStatus(receipt)
		w.PayoutID = &receipt.ID
		if receipt.TxHash != "" {
			w.TxHash = receipt.TxHash
		}
	case denied && attempt == 1 && w.PayoutID == nil:
		w.Status = payment.WithdrawalRejected
	case attempt != 0 && w.PayoutID == nil:
		w.Status = payment.WithdrawalReview
	default:
		if attempt == 0 {
			return w, 0, nil
		}
	}
	if (w.PayoutID == nil && (w.Attempts >= 3 || w.NextCheckAt == nil)) || w.Status == payment.WithdrawalFinalized {
		w.NextCheckAt = nil
	} else {
		w.NextCheckAt = &next
	}
	var account models.User
	if w.Status == payment.WithdrawalRejected || w.Status == payment.WithdrawalFailed {
		// The row lock and the immutable return ID make the reversal exactly once.
		returnID := uuid.New()
		w.ReturnID, w.ReturnedAt, w.NextCheckAt = &returnID, &now, nil
		changes := map[string]any{"balance": gorm.Expr("balance + ?", w.Amount)}
		if w.CashReserved {
			changes["withdrawable_balance"] = gorm.Expr("withdrawable_balance + ?", w.Amount)
		}
		result := tx.Model(&account).Clauses(clause.Returning{Columns: []clause.Column{{Name: "public_id"}}}).
			Where("id = ?", w.UserID).UpdateColumns(changes)
		if result.Error != nil {
			return w, 0, result.Error
		}
		if result.RowsAffected != 1 {
			return w, 0, gorm.ErrRecordNotFound
		}
	} else if w.Status != before {
		if err := tx.Select("public_id").Where("id = ?", w.UserID).Take(&account).Error; err != nil {
			return w, 0, err
		}
	}
	if w.Status != before {
		w.UpdatedAt = now
		if w.Status == payment.WithdrawalReview {
			if err := walletAlert(tx, w.UserID, "payout_review", w.ID.String()); err != nil {
				return w, 0, err
			}
		}
	}
	err = tx.Model(&w).UpdateColumns(map[string]any{
		"status": w.Status, "payout_id": w.PayoutID, "tx_hash": w.TxHash, "return_id": w.ReturnID,
		"returned_at": w.ReturnedAt, "updated_at": w.UpdatedAt, "next_check_at": w.NextCheckAt,
	}).Error
	return w, account.PublicID, err
}
