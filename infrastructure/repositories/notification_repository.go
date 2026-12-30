package repositories

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"core/application/ports"
	domainmedia "core/domain/media"
	"core/helpers"
	"core/models"
	"core/models/notifications"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type NotificationRepository struct {
	db               *gorm.DB
	snowFlakeNode    *helpers.Node
	newWebPushSender webPushSenderFactory
	publishInbox     func(recipient int64, kind string)
}

// SetInboxPublisher wires the optional realtime transport before workers start.
func (r *NotificationRepository) SetInboxPublisher(publish func(recipient int64, kind string)) {
	r.publishInbox = publish
}

func (r *NotificationRepository) DB() *gorm.DB {
	return r.db
}

func (r *NotificationRepository) Node() *helpers.Node {
	return r.snowFlakeNode
}

func NewNotificationRepository(db *gorm.DB, snowFlakeNode *helpers.Node) *NotificationRepository {
	return &NotificationRepository{
		db:               db,
		snowFlakeNode:    snowFlakeNode,
		newWebPushSender: defaultWebPushSenderFactory,
	}
}

func (r *NotificationRepository) NotifyPrivatePhotoAccessRequested(ctx context.Context, owner, viewer ports.PrivatePhotoUser, request ports.PrivatePhotoAccessRecord) error {
	sender, receiver, err := r.privatePhotoNotificationUsers(ctx, viewer.ID, owner.ID)
	if err != nil {
		return err
	}
	title := "Private photo request"
	body := "@" + viewer.UserName + " requested access to your private photos."
	payload := notifications.NotificationPayload{
		Title: title,
		Body:  body,
		Data: map[string]any{
			"request_id":    fmt.Sprint(request.PublicID),
			"owner_id":      fmt.Sprint(owner.PublicID),
			"viewer_id":     fmt.Sprint(viewer.PublicID),
			"status":        request.Status,
			"access_status": request.Status,
		},
	}
	return r.SendNotificationToUser(ctx, sender, receiver, notifications.NotificationTypePrivatePhotoAccessRequest, title, body, payload)
}

func (r *NotificationRepository) NotifyPrivatePhotoAccessResponded(ctx context.Context, owner, viewer ports.PrivatePhotoUser, request ports.PrivatePhotoAccessRecord) error {
	sender, receiver, err := r.privatePhotoNotificationUsers(ctx, owner.ID, viewer.ID)
	if err != nil {
		return err
	}
	title := "Private photo request updated"
	body := "@" + owner.UserName + " " + string(request.Status) + " your private photo request."
	payload := notifications.NotificationPayload{
		Title: title,
		Body:  body,
		Data: map[string]any{
			"request_id":    fmt.Sprint(request.PublicID),
			"owner_id":      fmt.Sprint(owner.PublicID),
			"viewer_id":     fmt.Sprint(viewer.PublicID),
			"status":        request.Status,
			"access_status": request.Status,
		},
	}
	updateErr := r.resolvePrivatePhotoRequestNotification(ctx, owner.ID, request)
	sendErr := r.SendNotificationToUser(ctx, sender, receiver, notifications.NotificationTypePrivatePhotoAccessResponse, title, body, payload)
	return errors.Join(updateErr, sendErr)
}

func (r *NotificationRepository) resolvePrivatePhotoRequestNotification(ctx context.Context, ownerID uuid.UUID, request ports.PrivatePhotoAccessRecord) error {
	var items []notifications.Notification
	if err := r.db.WithContext(ctx).
		Where("user_id = ? AND type = ?", ownerID, notifications.NotificationTypePrivatePhotoAccessRequest).
		Order("created_at DESC").
		Find(&items).Error; err != nil {
		return err
	}

	now := time.Now().UTC()
	for _, item := range items {
		data, ok := item.Payload.Data.(map[string]any)
		if !ok || fmt.Sprint(data["request_id"]) != fmt.Sprint(request.PublicID) {
			continue
		}
		if fmt.Sprint(data["status"]) != string(domainmedia.PrivatePhotoAccessPending) && fmt.Sprint(data["access_status"]) != string(domainmedia.PrivatePhotoAccessPending) {
			continue
		}
		data["status"] = request.Status
		data["access_status"] = request.Status
		payload := item.Payload
		payload.Data = data
		return r.db.WithContext(ctx).Model(&notifications.Notification{}).
			Where("id = ?", item.ID).
			Updates(map[string]any{
				"payload": payload,
				"is_read": true,
				"read_at": now,
			}).Error
	}
	return nil
}

func (r *NotificationRepository) privatePhotoNotificationUsers(ctx context.Context, senderID, receiverID uuid.UUID) (models.User, models.User, error) {
	var users []models.User
	if err := r.db.WithContext(ctx).Where("id IN ?", []uuid.UUID{senderID, receiverID}).Find(&users).Error; err != nil {
		return models.User{}, models.User{}, err
	}
	var sender, receiver models.User
	for _, user := range users {
		switch user.ID {
		case senderID:
			sender = user
		case receiverID:
			receiver = user
		}
	}
	if sender.ID == uuid.Nil || receiver.ID == uuid.Nil {
		return models.User{}, models.User{}, ports.ErrNotFound
	}
	return sender, receiver, nil
}

func (r *NotificationRepository) GetAllSubscriptions() ([]models.Subscription, error) {
	var users []models.User
	err := r.db.Find(&users).Error
	if err != nil {
		return nil, err
	}

	var allSubs []models.Subscription
	for _, user := range users {
		subs, err := decodePushSubscriptions(user.Subscriptions)
		if err == nil {
			allSubs = append(allSubs, subs...)
		}
	}

	return allSubs, nil
}

func (r *NotificationRepository) CreateNotification(ctx context.Context, senderUser uuid.UUID, receiverUser uuid.UUID, notifType, title, message string, payload notifications.NotificationPayload) (item *notifications.Notification, err error) {
	err = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		item, err = persistQueuedNotification(tx, senderUser, receiverUser, notifType, title, message, payload)
		return err
	})
	return item, err
}

func (r *NotificationRepository) SendNotificationToUser(ctx context.Context, sender models.User, receiver models.User, notificationType string, notificationTitle string, notificationMessage string, payload notifications.NotificationPayload) error {
	_, err := r.CreateNotification(ctx, sender.ID, receiver.ID, notificationType, notificationTitle, notificationMessage, payload)
	return err
}

func decodePushSubscriptions(raw []byte) ([]models.Subscription, error) {
	if strings.TrimSpace(string(raw)) == "null" {
		return nil, nil
	}
	items, err := helpers.DecodeJSONItems(raw)
	if err != nil {
		return nil, err
	}

	subscriptions := make([]models.Subscription, 0, len(items))
	for _, item := range items {
		var sub models.Subscription
		if err := json.Unmarshal(item, &sub); err != nil {
			continue
		}

		if strings.TrimSpace(sub.Endpoint) == "" {
			continue
		}
		if strings.TrimSpace(sub.Keys.Auth) == "" || strings.TrimSpace(sub.Keys.P256dh) == "" {
			continue
		}

		subscriptions = append(subscriptions, sub)
	}

	return subscriptions, nil
}

func isChatAlert(kind string) bool {
	return kind == notifications.NotificationTypeChatMessage || kind == notifications.NotificationTypeChatGroupAdded || kind == notifications.NotificationTypeMessageRead
}

func (r *NotificationRepository) FetchAndMarkShownNotifications(ctx context.Context, userID uuid.UUID, limit int) ([]notifications.Notification, error) {
	items := make([]notifications.Notification, 0)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		// Lock selection and acknowledgement together; concurrent polls claim
		// disjoint rows instead of showing the same notification twice.
		recipient := repositorySubquery(tx).Model(&models.User{}).Select("id").Where("id = ? AND mute_push_notifications = FALSE", userID)
		chatRecipient := repositorySubquery(tx).Model(&models.User{}).Select("id").Where("id = ? AND mute_chat_notifications = FALSE", userID)
		if err := visibleNotifications(tx, userID).Where("user_id IN (?)", recipient).
			Where("(type NOT IN ? OR user_id IN (?))", []string{notifications.NotificationTypeChatMessage, notifications.NotificationTypeChatGroupAdded, notifications.NotificationTypeMessageRead}, chatRecipient).Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("is_shown = FALSE AND is_read = FALSE").
			Order("created_at DESC, id DESC").Limit(normalizedMatchLimit(limit)).Find(&items).Error; err != nil {
			return err
		}
		if len(items) == 0 {
			return nil
		}
		now := time.Now().UTC()
		ids := make([]uuid.UUID, len(items))
		for i := range items {
			ids[i] = items[i].ID
			items[i].IsShown, items[i].ShownAt = true, &now
		}
		return tx.Model(&notifications.Notification{}).Where("id IN ?", ids).
			Updates(map[string]any{"is_shown": true, "shown_at": now}).Error
	})
	if err != nil {
		return nil, err
	}
	return items, nil
}

// Keep the inbox and one-shot browser delivery consistent after a block.
func visibleNotifications(db *gorm.DB, userID uuid.UUID) *gorm.DB {
	blocked := userRelationshipTargets(db, userID, models.EngagementKindBlocking, false)
	blocking := userRelationshipTargets(db, userID, models.EngagementKindBlocking, true)
	return db.Model(&notifications.Notification{}).
		Where("user_id = ? AND deleted_at IS NULL", userID).
		Where("(sender_id IS NULL OR (sender_id NOT IN (?) AND sender_id NOT IN (?)))", blocked, blocking)
}

func (r *NotificationRepository) MarkNotificationAsRead(ctx context.Context, userID, notificationID uuid.UUID, all bool) (int64, error) {
	if userID == uuid.Nil || all != (notificationID == uuid.Nil) {
		return 0, ports.ErrNotFound
	}
	scope := func() *gorm.DB {
		q := visibleNotifications(r.db.WithContext(ctx), userID)
		if !all {
			q = q.Where("id = ?", notificationID)
		}
		return q
	}
	// A repeated acknowledgement must preserve the original read timestamp.
	result := scope().Where("is_read = FALSE").Updates(map[string]any{
		"is_read": true, "read_at": time.Now().UTC(),
	})
	if result.Error != nil || all || result.RowsAffected != 0 {
		return result.RowsAffected, result.Error
	}
	var count int64
	if err := scope().Where("is_read = TRUE").Count(&count).Error; err != nil {
		return 0, err
	}
	if count == 0 {
		return 0, ports.ErrNotFound
	}
	return 0, nil
}
