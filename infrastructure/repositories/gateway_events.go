package repositories

import (
	"context"
	"core/constants"
	"core/models"
	"core/models/payment"
	"errors"

	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *PaymentRepository) SetWalletPublisher(publish func(int64)) { r.publishWallet = publish }

// Gateway retries use the same deterministic order / asset identity. Never
// reassign a wallet or silently change the terms of an existing address.
func (r *PaymentRepository) SaveDestination(ctx context.Context, d payment.GatewayDestination) error {
	db := r.db.WithContext(ctx)
	result := db.Clauses(clause.OnConflict{DoNothing: true}).Create(&d)
	if result.Error != nil || result.RowsAffected == 1 {
		return result.Error
	}
	var old payment.GatewayDestination
	if err := db.Where("id = ?", d.ID).Take(&old).Error; err != nil {
		return err
	}
	if old.UserID != d.UserID || old.Customer != d.Customer || old.DomainID != d.DomainID || old.MerchantID != d.MerchantID ||
		old.WalletID != d.WalletID || old.Units != d.Units || old.Currency != d.Currency || old.ChainID != d.ChainID || old.Decimals != d.Decimals ||
		!payment.SameGatewayAddress(old.Token, d.Token) || !payment.SameGatewayAddress(old.Address, d.Address) || !old.Amount.Equal(d.Amount) ||
		(old.PaymentID == nil) != (d.PaymentID == nil) || old.PaymentID != nil && *old.PaymentID != *d.PaymentID {
		return constants.ErrBillingConflict
	}
	return nil
}

// A delivery, its unique receipt and the balance increment commit together.
// A retry after rollback is safe. Only the account owner receives a signal.
func (r *PaymentRepository) SaveGatewayEvent(ctx context.Context, event payment.GatewayEvent) error {
	var recipient int64
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&event)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		if id, receipt, ok := event.Payout(); ok {
			var err error
			_, recipient, err = applyWithdrawal(tx, id, receipt, 0, false)
			return err
		}
		receipt, ok := event.Receipt()
		if !ok {
			return nil
		}
		var d payment.GatewayDestination
		err := tx.Where("domain_id = ? AND wallet_id = ? AND merchant_id = ?", event.DomainID, receipt.WalletID, event.MerchantID).Take(&d).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		credit, ok := d.Credit(event, receipt)
		if !ok {
			return nil
		}
		result = tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&credit)
		if result.Error != nil || result.RowsAffected == 0 {
			return result.Error
		}
		var account models.User
		result = tx.Model(&account).Clauses(clause.Returning{Columns: []clause.Column{{Name: "public_id"}}}).
			Where("id = ?", d.UserID).UpdateColumns(map[string]any{"balance": gorm.Expr("COALESCE(balance,0) + ?", credit.Amount), "withdrawable_balance": gorm.Expr("withdrawable_balance + ?", credit.Amount)})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected != 1 {
			return gorm.ErrRecordNotFound
		}
		recipient = account.PublicID
		return nil
	})
	if err == nil {
		r.publishBalance(recipient)
	}
	return err
}
