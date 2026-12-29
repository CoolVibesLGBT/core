package repositories

import (
	"context"
	"core/application/ports"
	"core/models"
	"slices"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (r *UserRepository) RevokeSession(ctx context.Context, identity ports.SessionIdentity) error {
	if identity.Key == "" || identity.UserID == uuid.Nil || identity.ValidUntil.IsZero() {
		return ports.ErrNotFound
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var user models.User
		if err := tx.Select("id", "subscriptions").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND public_id = ?", identity.UserID, identity.PublicID).Take(&user).Error; err != nil {
			return err
		}
		denial := models.RevokedSession{SessionKey: identity.Key, ValidUntil: identity.ValidUntil}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&denial).Error; err != nil {
			return err
		}
		// A malformed legacy notification record must never prevent logout.
		if subscriptions, err := decodePushSubscriptions(user.Subscriptions); err == nil {
			length := len(subscriptions)
			subscriptions = slices.DeleteFunc(subscriptions, func(sub models.Subscription) bool {
				return sub.SessionKey == identity.Key
			})
			if len(subscriptions) != length {
				if err := storeSubscriptions(tx, user.ID, subscriptions); err != nil {
					return err
				}
			}
		}
		// Keep cleanup bounded even after a long idle period.
		expired := repositorySubquery(tx).Model(&models.RevokedSession{}).
			Select("session_key").Where("valid_until < ?", time.Now().UTC()).
			Order("valid_until").Limit(128).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"})
		return tx.Where("session_key IN (?)", expired).Delete(&models.RevokedSession{}).Error
	})
}
