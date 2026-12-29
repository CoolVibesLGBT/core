package repositories

import (
	"context"
	"core/application/ports"
	"core/constants"
	"core/helpers"
	"core/models"
	"core/models/chat"
	"core/models/post"
	"core/models/post/payloads"
	"errors"
	"testing"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

type privateMessageFixture struct {
	repo      *ChatRepository
	mediaRepo *MediaRepository
	room      *chat.Chat
	author    models.User
	peer      models.User
	outsider  models.User
}

func newPrivateMessageFixture(t *testing.T) privateMessageFixture {
	t.Helper()
	t.Chdir(t.TempDir())
	db := privatePhotoIntegrationDB(t)
	if err := db.AutoMigrate(&post.Post{}, &chat.Chat{}, &chat.ChatParticipant{}, &payloads.Event{}, &payloads.Poll{}, &models.Hashtag{}); err != nil {
		t.Fatal(err)
	}
	// Hydration preloads locations even for messages without a location.
	if err := db.Exec("CREATE TABLE locations (id uuid, contentable_id uuid, contentable_type text, deleted_at timestamptz)").Error; err != nil {
		t.Fatal(err)
	}
	author, peer := privatePhotoTestUsers(t, db)
	author.DefaultLanguage = "en"
	outsider := models.User{ID: uuid.New(), PublicID: 30, UserName: "outsider", UserRole: constants.UserRoleUser}
	if err := db.Omit(clause.Associations).Create(&outsider).Error; err != nil {
		t.Fatal(err)
	}
	node, err := helpers.NewDefaultNode()
	if err != nil {
		t.Fatal(err)
	}
	// Queue notifications in the fixture database without starting a push worker.
	notifications := NewNotificationRepository(db, node)
	mediaRepo := NewMediaRepository(db, node)
	posts := NewPostRepository(db, node, mediaRepo, nil, notifications)
	repo := NewChatRepository(db, node, posts, nil, notifications)
	room, err := repo.CreatePrivateChat(author.ID, peer.ID)
	if err != nil {
		t.Fatal(err)
	}
	return privateMessageFixture{
		repo: repo, mediaRepo: mediaRepo, room: room,
		author: author, peer: peer, outsider: outsider,
	}
}

func TestChatEditAndReplyIntegration(t *testing.T) {
	f := newPrivateMessageFixture(t)
	repo, entity, author := f.repo, f.room, f.author
	ctx := context.Background()
	values := map[string][]string{"chat_id": {entity.ID.String()}, "content": {"original"}}
	original, err := repo.AddMessageToChat(ctx, values, nil, &author)
	if err != nil {
		t.Fatal(err)
	}
	edited, err := repo.EditMessage(ctx, &author, entity.ID, original.ID, "edited text")
	if err != nil {
		t.Fatal(err)
	}
	if edited.Content == nil || (*edited.Content)["en"] != "edited text" {
		t.Fatal("edit did not persist")
	}
	if _, err := repo.EditMessage(ctx, &f.outsider, entity.ID, original.ID, "intrusion"); !errors.Is(err, chat.ErrNotParticipant) {
		t.Fatalf("nonparticipant edit: %v", err)
	}
	values["reply_to"] = []string{original.ID.String()}
	values["content"] = []string{"reply"}
	reply, err := repo.AddMessageToChat(ctx, values, nil, &author)
	if err != nil {
		t.Fatal(err)
	}
	if reply.ParentID == nil || *reply.ParentID != original.ID {
		t.Fatal("reply link was not stored")
	}
	page, err := repo.ListChatMessages(ctx, ports.ChatMessageListQuery{ChatID: entity.ID, UserID: author.ID, Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	if len(page.Messages) != 2 || page.Messages[1].Parent == nil || page.Messages[1].Parent.ID != original.ID {
		t.Fatal("reply parent missing after history reload")
	}
	values["reply_to"] = []string{uuid.NewString()}
	if _, err := repo.AddMessageToChat(ctx, values, nil, &author); !errors.Is(err, chat.ErrInvalidReply) {
		t.Fatalf("unavailable reply accepted: %v", err)
	}
	if err := repo.DeleteMessageForUser(ctx, &author, entity.ID, author.ID, original.ID); err != nil {
		t.Fatal(err)
	}
	values["reply_to"] = []string{original.ID.String()}
	if _, err := repo.AddMessageToChat(ctx, values, nil, &author); !errors.Is(err, chat.ErrInvalidReply) {
		t.Fatalf("deleted reply accepted: %v", err)
	}
	if _, err := repo.EditMessage(ctx, &author, entity.ID, original.ID, "resurrect"); !errors.Is(err, chat.ErrMessageNotFound) {
		t.Fatalf("deleted edit accepted: %v", err)
	}
	if _, err := repo.EditMessage(ctx, &f.peer, entity.ID, reply.ID, "not mine"); !errors.Is(err, chat.ErrPermissionDenied) {
		t.Fatalf("another author's edit accepted: %v", err)
	}
}
