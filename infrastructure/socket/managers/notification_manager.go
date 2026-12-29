// socket/notification_store.go

package managers

import (
	"context"
	"core/application/ports"
	"github.com/google/uuid"
)

type NotificationManager struct {
	notificationRepo ports.NotificationReadMarker
}

func NewNotificationManager(notificationRepo ports.NotificationReadMarker) *NotificationManager {
	return &NotificationManager{notificationRepo: notificationRepo}
}

func (m *NotificationManager) MarkNotificationAsRead(ctx context.Context, userID, notificationID uuid.UUID) (int64, error) {
	return m.notificationRepo.MarkNotificationAsRead(ctx, userID, notificationID, false)
}
