package repositories

import (
	"context"
	"core/application/ports"
	"core/application/types"
	domainuser "core/domain/user"
	"core/models/notifications"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestInboxPagesAndAcknowledgementsIntegration(t *testing.T) {
	db := socialGraphIntegrationDB(t)
	owner, peer := privatePhotoTestUsers(t, db)
	ctx := context.Background()
	nr := NewNotificationRepository(db, nil)
	ur := NewUserRepository(db, nil, nil, NewEngagementRepository(db), nr)
	now := time.Now().UTC().Truncate(time.Microsecond)
	var items []notifications.Notification
	for i := 0; i < 7; i++ {
		item := notifications.Notification{ID: uuid.New(), SenderID: &peer.ID, UserID: owner.ID, CreatedAt: now, Type: "like"}
		if i == 5 {
			item.UserID = peer.ID
		}
		if i == 6 {
			item.DeletedAt = &now
		}
		items = append(items, item)
	}
	if err := db.Create(&items).Error; err != nil {
		t.Fatal(err)
	}
	ids := map[uuid.UUID]bool{}
	var cursor *types.MatchListCursor
	for page := 0; page < 3; page++ {
		rows, next, err := ur.FetchUserNotifications(ctx, &owner, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		for _, n := range rows {
			if ids[n.ID] || n.UserID != owner.ID || n.DeletedAt != nil || n.Sender == nil || n.Sender.ID != peer.ID {
				t.Fatalf("wrong inbox page %d: %+v", page, n)
			}
			ids[n.ID] = true
		}
		if (page == 2) != (next == nil) {
			t.Fatalf("unexpected cursor on page %d: %v", page, next)
		}
		cursor = next
	}
	if len(ids) != 5 {
		t.Fatalf("saw %d items instead of 5", len(ids))
	}
	for _, id := range []uuid.UUID{items[5].ID, items[6].ID, uuid.Nil} {
		if _, err := nr.MarkNotificationAsRead(ctx, owner.ID, id, false); !errors.Is(err, ports.ErrNotFound) {
			t.Fatalf("invalid acknowledgement: %v", err)
		}
	}
	for _, want := range []int64{1, 0} {
		if got, err := nr.MarkNotificationAsRead(ctx, owner.ID, items[0].ID, false); err != nil || got != want {
			t.Fatalf("ack count=%d err=%v", got, err)
		}
	}
	if got, err := nr.MarkNotificationAsRead(ctx, owner.ID, uuid.Nil, true); err != nil || got != 4 {
		t.Fatalf("all count=%d err=%v", got, err)
	}
	if rows, err := nr.FetchAndMarkShownNotifications(ctx, owner.ID, 10); err != nil || len(rows) != 0 {
		t.Fatalf("acknowledged items still delivered: %v %v", rows, err)
	}
	var count int64
	if err := db.Model(&notifications.Notification{}).Where("is_read AND read_at IS NOT NULL").Count(&count).Error; err != nil || count != 5 {
		t.Fatalf("read rows=%d err=%v", count, err)
	}
	if _, err := NewEngagementRepository(db).ApplyReciprocalUserInteraction(ctx, peer.ID, owner.ID, socialIntent(t, domainuser.InteractionBlock, true)); err != nil {
		t.Fatal(err)
	}
	if rows, _, err := ur.FetchUserNotifications(ctx, &owner, nil, 10); err != nil || len(rows) != 0 {
		t.Fatalf("blocked items visible: %d %v", len(rows), err)
	}
}
