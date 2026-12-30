package repositories

import (
	"context"
	domainuser "core/domain/user"
	"core/models/chat"
	"core/models/post"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func TestPrivateChatDeliveryRejectsInvalidActorsBeforeQuery(t *testing.T) {
	actor := uuid.New()
	for _, pair := range [][2]uuid.UUID{{actor, actor}, {uuid.Nil, actor}, {actor, uuid.Nil}} {
		if err := authorizePrivateChatPair(nil, pair[0], pair[1]); !errors.Is(err, chat.ErrPermissionDenied) {
			t.Fatalf("unexpected error %v", err)
		}
	}
	db := newDryRunTaxonomyDB(t)
	room := &chat.Chat{ID: uuid.New(), Type: chat.ChatTypePrivate}
	if err := authorizeRoomDelivery(db, room, actor); !errors.Is(err, chat.ErrPermissionDenied) {
		t.Fatalf("private room without a peer: %v", err)
	}
	room.Type = chat.ChatTypeGroup
	if err := authorizeRoomDelivery(db, room, actor); err != nil {
		t.Fatal(err)
	}
	if err := authorizeRoomDelivery(db, room, uuid.Nil); !errors.Is(err, chat.ErrNotParticipant) {
		t.Fatal(err)
	}
	if err := cancelPendingDelivery(nil, actor, &post.Post{AuthorID: uuid.New()}); !errors.Is(err, chat.ErrMessageNotFound) {
		t.Fatal(err)
	}
}

func TestChatPreviewExcludesUnpublishedExpiredAndDeletedMessages(t *testing.T) {
	db := newDryRunTaxonomyDB(t)
	viewer := uuid.New()
	query := visibleChatMessages(activeMessageScope(time.Now())(db), viewer, nil).Find(&[]post.Post{})
	sql := strings.ToLower(query.Statement.SQL.String())
	for _, part := range []string{"posts.scheduled_at is null", "posts.expires_at", "posts.id not in", "engager_id", "contentable_type"} {
		if query.Error != nil || !strings.Contains(sql, part) {
			t.Fatalf("preview missing %s: %v %s", part, query.Error, sql)
		}
	}
}

func TestBlockStopsExistingPrivateChatAndPendingDeliveryIntegration(t *testing.T) {
	f := prepareChatMutationFixture(t)
	ctx := context.Background()
	sender, recipient := f.author, f.member
	room, err := f.repo.CreatePrivateChat(sender.ID, recipient.ID)
	if err != nil {
		t.Fatal(err)
	}
	second, err := f.repo.CreatePrivateChat(recipient.ID, sender.ID)
	if err != nil || second.ID != room.ID {
		t.Fatalf("chat reuse: %v %v", second, err)
	}
	due := time.Now().Add(-time.Minute).UTC()
	message := f.message
	message.ID = uuid.New()
	message.PublicID = time.Now().UnixNano() + 200
	message.ContentableID = &room.ID
	message.ScheduledAt = &due
	if err := f.db.Omit(clause.Associations).Create(&message).Error; err != nil {
		t.Fatal(err)
	}
	reopened, err := f.repo.GetPrivateChatBetweenUsers(sender.ID, recipient.ID)
	if err != nil || len(reopened.Messages) != 0 {
		t.Fatalf("pending message visible: %v", err)
	}
	setBlock := func(enabled bool) {
		intent, err := domainuser.NewSetInteractionState(domainuser.InteractionBlock, enabled)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = NewEngagementRepository(f.db).ApplyReciprocalUserInteraction(ctx, recipient.ID, sender.ID, intent); err != nil {
			t.Fatal(err)
		}
	}
	setBlock(true)
	deny := func(op string, err error) {
		t.Helper()
		if !errors.Is(err, chat.ErrPermissionDenied) {
			t.Fatalf("%s returned %v", op, err)
		}
	}
	_, err = f.repo.GetPrivateChatBetweenUsers(sender.ID, recipient.ID)
	deny("reopen", err)
	_, err = f.repo.CreatePrivateChat(sender.ID, recipient.ID)
	deny("create", err)
	deny("typing", f.repo.SendTypingEvent(room.ID, sender.ID, true))
	deny("typing reverse", f.repo.SendTypingEvent(room.ID, recipient.ID, true))
	_, err = f.repo.AddMessageToChat(ctx, map[string][]string{"chat_id": {room.ID.String()}, "content": {"blocked"}}, nil, &sender)
	deny("send", err)
	_, err = f.repo.ForwardMessages(ctx, &sender, f.chat.ID, room.ID, []uuid.UUID{f.message.ID}, "")
	deny("forward", err)
	deny("publish now", f.repo.SendScheduledNow(ctx, &sender, room.ID, message.ID))
	// Process just the due message in this isolated transaction.
	published, err := f.repo.PublishScheduledMessages(ctx, due.Add(time.Second), 1)
	if err != nil || len(published) != 0 {
		t.Fatalf("blocked delivery: %v %v", published, err)
	}
	if err := f.db.First(&post.Post{}, "id = ?", message.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("scheduled message not cancelled: %v", err)
	}
	setBlock(false)
	if err := f.repo.SendTypingEvent(room.ID, sender.ID, true); err != nil {
		t.Fatal(err)
	}
}
