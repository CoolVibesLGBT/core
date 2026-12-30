package usecases

import (
	"core/application/types"
	"core/models/notifications"
	"time"

	"github.com/google/uuid"
)

// NotificationView intentionally excludes the sender account, wallet, socket,
// internal user UUIDs and private storage metadata from the wire format.
type NotificationView struct {
	ID        uuid.UUID                         `json:"id"`
	SenderID  types.SnowflakeID                 `json:"sender_id,omitempty"`
	Sender    *types.PublicUserSummary          `json:"sender,omitempty"`
	UserID    types.SnowflakeID                 `json:"user_id"`
	Type      string                            `json:"type"`
	Title     string                            `json:"title"`
	Message   string                            `json:"message"`
	Payload   notifications.NotificationPayload `json:"payload"`
	IsRead    bool                              `json:"is_read"`
	IsShown   bool                              `json:"is_shown"`
	CreatedAt time.Time                         `json:"created_at"`
	ReadAt    *time.Time                        `json:"read_at,omitempty"`
	ShownAt   *time.Time                        `json:"shown_at,omitempty"`
}

func InboxNotification(n *notifications.Notification, recipient int64) NotificationView {
	item := NotificationView{ID: n.ID, UserID: types.SnowflakeID(recipient), Type: n.Type, Title: n.Title, Message: n.Message,
		Payload: n.Payload, IsRead: n.IsRead, IsShown: n.IsShown, CreatedAt: n.CreatedAt, ReadAt: n.ReadAt, ShownAt: n.ShownAt}
	if sender := n.Sender; sender != nil {
		item.SenderID = types.SnowflakeID(sender.PublicID)
		item.Sender = &types.PublicUserSummary{ID: item.SenderID, PublicID: item.SenderID, UserName: sender.UserName, DisplayName: sender.DisplayName}
		if sender.Avatar != nil && sender.Avatar.IsPublic {
			item.Sender.Avatar = publicUserMediaFromModel(sender.Avatar)
		}
	}
	return item
}
