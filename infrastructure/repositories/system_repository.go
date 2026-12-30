package repositories

import (
	"context"
	"core/application/ports"
	"core/helpers"
	"core/models"
	"core/models/payment"
	eventkinds "core/models/post/payloads"
	"encoding/json"
	"errors"
	"hash/crc32"
	"slices"
	"strconv"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type SystemRepository struct {
	db *gorm.DB
}

func NewSystemRepository(db *gorm.DB) *SystemRepository {
	return &SystemRepository{db: db}
}

func (r *SystemRepository) GetPreferences(ctx context.Context) (models.PreferencesData, error) {
	return preferenceCatalog(r.db.WithContext(ctx))
}

func preferenceCatalog(db *gorm.DB) (models.PreferencesData, error) {
	var row models.Preferences
	err := db.Select("data").First(&row).Error
	return row.Data, err
}

func (r *SystemRepository) GetEventKinds(ctx context.Context) ([]eventkinds.EventKind, error) {
	var items []eventkinds.EventKind
	err := r.db.WithContext(ctx).Model(&eventkinds.EventKind{}).Order("display_order ASC").Find(&items).Error
	return items, err
}

func (r *SystemRepository) GetReportKinds(ctx context.Context) ([]models.ReportKind, error) {
	var items []models.ReportKind
	err := r.db.WithContext(ctx).Model(&models.ReportKind{}).Order("display_order ASC").Find(&items).Error
	return items, err
}

func (r *SystemRepository) GetVapidPublicKey(ctx context.Context) (string, error) {
	key, err := helpers.CreateVapidKeys(r.db.WithContext(ctx))
	if err != nil {
		return "", err
	}
	return key.PublicKey, nil
}

// A browser endpoint belongs to one current session. Serialize the first
// registration as well as changes of account, and lock users in UUID order.
func (r *SystemRepository) SaveVapidSubscription(ctx context.Context, userID uuid.UUID, newSub models.Subscription) error {
	if userID == uuid.Nil || newSub.SessionKey == "" || newSub.Endpoint == "" {
		return ports.ErrNotFound
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Bound the number of lock records and keep endpoint URLs out of them.
		shard := crc32.ChecksumIEEE([]byte(newSub.Endpoint)) % 1024
		if err := lockTransactionResource(tx, "push:"+strconv.Itoa(int(shard))).Error; err != nil {
			return err
		}
		filter, err := json.Marshal([]map[string]string{{"endpoint": newSub.Endpoint}})
		if err != nil {
			return err
		}
		var users []models.User
		if err := tx.Select("id", "subscriptions", "mute_push_notifications").Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? OR subscriptions @> ?::jsonb OR subscriptions ->> 'endpoint' = ?", userID, string(filter), newSub.Endpoint).
			Order("id").Find(&users).Error; err != nil {
			return err
		}
		// Logout takes the same row lock before invalidating this session.
		var revoked int64
		if err := tx.Model(&models.RevokedSession{}).Where("session_key = ?", newSub.SessionKey).Count(&revoked).Error; err != nil {
			return err
		}
		if revoked != 0 {
			return ports.ErrNotFound
		}
		found := false
		for _, user := range users {
			mine := user.ID == userID
			if mine && user.MutePushNotifications {
				return ports.ErrNotFound
			}
			found = found || mine
			subscriptions, err := decodePushSubscriptions(user.Subscriptions)
			if err != nil {
				return err
			}
			next := subscriptionsForEndpoint(subscriptions, newSub, mine)
			if slices.Equal(next, subscriptions) {
				continue
			}
			if err := storeSubscriptions(tx, user.ID, next); err != nil {
				return err
			}
		}
		if !found {
			return ports.ErrNotFound
		}
		return nil
	})
}

func subscriptionsForEndpoint(existing []models.Subscription, current models.Subscription, mine bool) []models.Subscription {
	next := make([]models.Subscription, 0, len(existing)+1)
	for _, sub := range existing {
		if sub.Endpoint == current.Endpoint || (mine && sub.SessionKey == current.SessionKey) {
			continue
		}
		next = append(next, sub)
	}
	if mine {
		next = append(next, current)
	}
	return next
}

func storeSubscriptions(tx *gorm.DB, userID uuid.UUID, subscriptions []models.Subscription) error {
	raw, err := json.Marshal(subscriptions)
	if err != nil {
		return err
	}
	return tx.Model(&models.User{}).Where("id = ?", userID).UpdateColumn("subscriptions", datatypes.JSON(raw)).Error
}

func (r *SystemRepository) GetPaymentMethod(ctx context.Context) (*payment.PaymentMethod, error) {
	var pm payment.PaymentMethod
	if err := r.db.WithContext(ctx).First(&pm).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ports.ErrNotFound
		}
		return nil, err
	}
	return &pm, nil
}
