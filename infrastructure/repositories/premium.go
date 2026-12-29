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

func (r *PaymentRepository) PremiumAccount(ctx context.Context, userID uuid.UUID) (payment.PremiumAccount, error) {
	var row struct {
		payment.PremiumAccount
		Premium bool
	}
	err := r.db.WithContext(ctx).Model(&models.User{}).
		Select("users.id AS user_id, users.is_premium AS premium, p.customer_id, p.live, p.session_id, p.price_id, p.granted, p.manage, p.version").
		Joins("LEFT JOIN premium_accounts p ON p.user_id = users.id").
		Where("users.id = ?", userID).Take(&row).Error
	row.IsPremium = row.Premium
	return row.PremiumAccount, err
}

func (r *PaymentRepository) PremiumOwner(ctx context.Context, customerID string) (uuid.UUID, error) {
	var account payment.PremiumAccount
	err := r.db.WithContext(ctx).Select("premium_accounts.user_id").
		Joins("JOIN users ON users.id = premium_accounts.user_id AND users.deleted_at IS NULL").
		Where("customer_id = ?", customerID).Take(&account).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return uuid.Nil, nil
	}
	return account.UserID, err
}

// Stripe calls finish before this transaction. Reject stale responses, even
// when a webhook and an interactive request started from the same version.
func (r *PaymentRepository) SavePremium(ctx context.Context, account payment.PremiumAccount) error {
	if account.UserID == uuid.Nil || account.CustomerID == "" {
		return constants.ErrInvalidInput
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user models.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, is_premium").
			Where("id = ?", account.UserID).Take(&user).Error; err != nil {
			return err
		}
		if account.IsPremium != user.IsPremium {
			return constants.ErrBillingConflict
		}
		if account.Version == 0 {
			if account.Granted || user.IsPremium {
				return constants.ErrBillingConflict
			}
			account.Version = 1
			result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&account)
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected != 1 {
				return constants.ErrBillingConflict
			}
			return nil
		}
		var previous payment.PremiumAccount
		err := tx.Where("user_id = ? AND customer_id = ? AND live = ? AND version = ?", account.UserID, account.CustomerID, account.Live, account.Version).Take(&previous).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return constants.ErrBillingConflict
		}
		if err != nil {
			return err
		}
		if previous.Granted != account.Granted || (account.Granted && !user.IsPremium) {
			if user.IsPremium && !previous.Granted {
				return constants.ErrBillingConflict
			}
			if err := tx.Model(&user).Update("is_premium", account.Granted).Error; err != nil {
				return err
			}
		}
		account.Version++
		return tx.Model(&previous).Select("session_id", "price_id", "granted", "manage", "version").Updates(&account).Error
	})
}

// Network I/O happens outside the user lock. The final check serializes
// deletion with SavePremium and rejects a new checkout opened in between.
func (r *UserRepository) deleteWithMembership(db *gorm.DB, owner uuid.UUID) error {
	ctx, cancel := context.WithTimeout(db.Statement.Context, 12*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	var account payment.PremiumAccount
	if err := db.Where("user_id = ?", owner).Limit(1).Find(&account).Error; err != nil {
		return err
	}
	if account.CustomerID != "" {
		if r.premiumGateway == nil {
			return constants.ErrBillingUnavailable
		}
		if err := r.premiumGateway.StopRenewal(ctx, account); err != nil {
			return err
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		var user models.User
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").Where("id = ?", owner).Take(&user).Error; err != nil {
			return err
		}
		var latest payment.PremiumAccount
		if err := tx.Where("user_id = ?", owner).Limit(1).Find(&latest).Error; err != nil {
			return err
		}
		if latest.CustomerID != account.CustomerID || latest.SessionID != account.SessionID {
			return constants.ErrBillingConflict
		}
		return tx.Where("id = ?", owner).Delete(&models.User{}).Error
	})
}
