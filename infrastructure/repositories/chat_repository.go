package repositories

import (
	"bytes"
	"context"
	"core/application/ports"
	"core/application/types"
	"core/constants"
	domainmedia "core/domain/media"
	"core/helpers"
	"core/infrastructure/storage"
	"core/models"
	"core/models/chat"
	"core/models/notifications"
	"core/models/utils"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/go-playground/form/v4"

	"core/models/post"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

type ChatRepository struct {
	db               *gorm.DB
	snowFlakeNode    *helpers.Node
	postRepo         *PostRepository
	userRepo         *UserRepository
	notificationRepo *NotificationRepository
}

func (r *ChatRepository) DB() *gorm.DB {
	return r.db
}

func (r *ChatRepository) Node() *helpers.Node {
	return r.snowFlakeNode
}

func NewChatRepository(db *gorm.DB, snowFlakeNode *helpers.Node, postRepo *PostRepository, userRepo *UserRepository, notificationRepo *NotificationRepository) *ChatRepository {
	return &ChatRepository{db: db, snowFlakeNode: snowFlakeNode, postRepo: postRepo, userRepo: userRepo, notificationRepo: notificationRepo}
}

func activeMessageScope(now time.Time) func(*gorm.DB) *gorm.DB {
	return func(db *gorm.DB) *gorm.DB {
		return db.Where("posts.scheduled_at IS NULL").Where("(posts.expires_at IS NULL OR posts.expires_at > ?)", now)
	}
}

func hideMessageContent(message *post.Post, viewedOnce bool) {
	message.Content = nil
	message.Title = nil
	message.Summary = nil
	message.Attachments = nil
	message.ContentHidden = true
	message.ViewedOnce = viewedOnce
}

func (r *ChatRepository) consumedViewOnceIDs(userID uuid.UUID, messageIDs []uuid.UUID) (map[uuid.UUID]struct{}, error) {
	consumed := make(map[uuid.UUID]struct{})
	if userID == uuid.Nil || len(messageIDs) == 0 {
		return consumed, nil
	}
	var ids []uuid.UUID
	if err := r.db.Model(&models.EngagementDetail{}).
		Joins("JOIN engagements ON engagements.id = engagement_details.engagement_id").
		Where("engagement_details.kind = ? AND engagement_details.engager_id = ?", models.EngagementKindChatMessageOpened, userID).
		Where("engagements.contentable_type = ? AND engagements.contentable_id IN ?", models.EngagementContentableTypeMessage, messageIDs).
		Pluck("engagements.contentable_id", &ids).Error; err != nil {
		return nil, err
	}
	for _, id := range ids {
		consumed[id] = struct{}{}
	}
	return consumed, nil
}

// sanitizeMessagesForViewer removes every media locator (including nested
// storage_path and variants) simply by omitting attachments until the viewer
// is authorized to receive the opened payload.
func (r *ChatRepository) sanitizeMessagesForViewer(messages []*post.Post, userID uuid.UUID) error {
	disappearingIDs := make([]uuid.UUID, 0)
	for _, message := range messages {
		if message != nil && message.AuthorID != userID && (message.ViewOnce || message.ExpiresInSeconds != nil) {
			disappearingIDs = append(disappearingIDs, message.ID)
		}
	}
	viewedByUser, err := r.consumedViewOnceIDs(userID, disappearingIDs)
	if err != nil {
		return err
	}
	for _, message := range messages {
		if message == nil || message.AuthorID == userID {
			continue
		}
		_, viewed := viewedByUser[message.ID]
		if message.ViewOnce || (message.ExpiresInSeconds != nil && !viewed) {
			hideMessageContent(message, viewed)
		}
	}
	return nil
}

func postPointers(messages []post.Post) []*post.Post {
	result := make([]*post.Post, 0, len(messages))
	seen := make(map[uuid.UUID]struct{})
	var appendMessage func(*post.Post)
	appendMessage = func(message *post.Post) {
		if message == nil {
			return
		}
		if _, ok := seen[message.ID]; ok {
			return
		}
		seen[message.ID] = struct{}{}
		result = append(result, message)
		appendMessage(message.Parent)
	}
	for i := range messages {
		appendMessage(&messages[i])
	}
	return result
}

func validateMessageForm(values map[string][]string, files []*domainmedia.UploadedFile) error {
	emoticon, err := chat.ParseEmoticonExtras(values["extras"])
	if err != nil {
		return err
	}
	viewOnce, err := chat.ParseViewOnce(values["view_once"])
	if err != nil {
		return err
	}
	if _, err := chat.ParseExpiresInSeconds(values["expires_in_seconds"]); err != nil {
		return err
	}
	if viewOnce && emoticon != nil {
		return chat.ErrInvalidViewOnce
	}
	if viewOnce {
		if len(files) != 1 || !isImageUpload(files[0]) {
			return chat.ErrInvalidViewOnce
		}
	}
	for _, value := range values["content"] {
		if strings.TrimSpace(value) != "" {
			return nil
		}
	}
	if emoticon != nil {
		return nil
	}
	if len(files) > 0 {
		return nil
	}
	return chat.ErrEmptyMessage
}

func isImageUpload(file *domainmedia.UploadedFile) bool {
	if file == nil {
		return false
	}
	return isImageFile(file.ContentType, file.Filename)
}

func isImageFile(contentType, filename string) bool {
	mimeType := strings.ToLower(strings.TrimSpace(contentType))
	if strings.HasPrefix(mimeType, constants.MIMEImagePrefix) {
		return true
	}
	if mimeType != "" && mimeType != constants.MIMEOctetStream {
		return false
	}
	switch strings.ToLower(filepath.Ext(filename)) {
	case ".jpg", ".jpeg", ".png", ".webp", ".gif", ".heic", ".heif", ".avif":
		return true
	default:
		return false
	}
}

func (r *ChatRepository) activeParticipantQuery(ctx context.Context, chatID, userID uuid.UUID) *gorm.DB {
	return r.db.WithContext(ctx).
		Model(&chat.ChatParticipant{}).
		Where("chat_id = ? AND user_id = ? AND left_at IS NULL", chatID, userID)
}

func (r *ChatRepository) ensureActiveParticipant(ctx context.Context, chatID, userID uuid.UUID) error {
	var participant chat.ChatParticipant
	err := r.activeParticipantQuery(ctx, chatID, userID).
		Take(&participant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return chat.ErrNotParticipant
	}
	return err
}

func (r *ChatRepository) CreateChat(chat *chat.Chat) error {
	return r.db.Create(chat).Error
}

func (r *ChatRepository) GetChatByID(id uuid.UUID) (*chat.Chat, error) {
	var chatObj chat.Chat
	now := time.Now()
	err := r.db.Preload("Participants").Preload("Messages", activeMessageScope(now)).Where("id = ?", id).First(&chatObj).Error
	if err != nil {
		return nil, err
	}
	return &chatObj, nil
}

func (r *ChatRepository) GetChatByIDWithoutRelations(chatID uuid.UUID) (*chat.Chat, error) {
	var chatObj chat.Chat
	err := r.db.Where("id = ?", chatID).First(&chatObj).Error
	if err != nil {
		return nil, err
	}
	return &chatObj, nil
}

func (r *ChatRepository) GetChatsByUserIDW(userID uuid.UUID) ([]chat.Chat, error) {
	return r.GetChatsByUserID(userID)
}

func (r *ChatRepository) GetChatsByUserID(userID uuid.UUID) ([]chat.Chat, error) {
	page, err := r.ListChats(context.Background(), ports.ChatListQuery{
		UserID: userID,
		Limit:  constants.DEFAULT_LIMIT,
	})
	return page.Chats, err
}

const chatListActivityExpression = "COALESCE(chats.last_message_timestamp, chats.created_at)"

func chatUserReadScope(db *gorm.DB) *gorm.DB {
	// Presence columns feed the participant header ("online" / "last seen"); socket_id stays unread.
	return db.Select("id", "public_id", "user_name", "display_name", "avatar_id", "is_online", "last_online")
}

func chatMediaReadScope(db *gorm.DB) *gorm.DB {
	return db.Select("id", "public_id", "file_id")
}

func chatAttachmentMediaReadScope(db *gorm.DB) *gorm.DB {
	// owner columns are required by GORM to attach polymorphic media rows to
	// their posts; the application DTO still omits them from every response.
	return db.Select("id", "public_id", "file_id", "owner_id", "owner_type")
}

func chatAvatarFileReadScope(db *gorm.DB) *gorm.DB {
	return db.Select("id", "url", "variants")
}

func chatAttachmentFileReadScope(db *gorm.DB) *gorm.DB {
	return db.Select("id", "url", "mime_type", "name", "variants")
}

func (r *ChatRepository) chatsByUserIDQuery(ctx context.Context, query ports.ChatListQuery) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	now := time.Now()
	db := r.db.WithContext(ctx).
		Model(&chat.Chat{}).
		Where("chats.deleted_at IS NULL").
		Where("chats.id IN (?)", repositorySubquery(r.db).Model(&chat.ChatParticipant{}).
			Select("chat_id").Where("user_id = ? AND left_at IS NULL", query.UserID).
			Where("cleared_at IS NULL OR chats.last_message_timestamp IS NULL OR chats.last_message_timestamp > cleared_at")).
		Where("chats.id NOT IN (?)", deletedChatContentIDs(r.db, models.EngagementContentableTypeChat,
			query.UserID, models.EngagementKindChatDeletedForMe, models.EngagementKindChatDeletedForAll)).
		Preload("Avatar", chatMediaReadScope).Preload("Avatar.File", chatAvatarFileReadScope).
		Preload("Cover", chatMediaReadScope).Preload("Cover.File", chatAvatarFileReadScope).
		Preload("Hero", chatMediaReadScope).Preload("Hero.File", chatAvatarFileReadScope).
		Preload("Participants", "left_at IS NULL").
		Preload("Participants.User", chatUserReadScope).
		Preload("Participants.User.Avatar", chatMediaReadScope).
		Preload("Participants.User.Avatar.File", chatAvatarFileReadScope).
		Preload("LastMessage", func(db *gorm.DB) *gorm.DB {
			return visibleChatMessages(activeMessageScope(now)(db.Where("posts.deleted_at IS NULL")), query.UserID, nil)
		}).
		Preload("LastMessage.Author", chatUserReadScope).
		Preload("LastMessage.Attachments", chatAttachmentMediaReadScope).
		Preload("LastMessage.Attachments.File", chatAttachmentFileReadScope).
		Preload("LastMessage.Author.Avatar", chatMediaReadScope).
		Preload("LastMessage.Author.Avatar.File", chatAvatarFileReadScope)

	if query.Cursor != nil {
		db = db.Where(
			"("+chatListActivityExpression+" < ?) OR ("+chatListActivityExpression+" = ? AND chats.id < ?)",
			query.Cursor.ActivityAt,
			query.Cursor.ActivityAt,
			query.Cursor.ChatID,
		)
	}
	return db
}

func (r *ChatRepository) ListChats(ctx context.Context, query ports.ChatListQuery) (ports.ChatListPage, error) {
	limit := boundedRepositoryChatLimit(query.Limit)
	query.Limit = limit

	var chats []chat.Chat
	err := r.chatsByUserIDQuery(ctx, query).
		Order(chatListActivityExpression + " DESC, chats.id DESC").
		Limit(limit + 1).
		Find(&chats).Error
	if err != nil {
		return ports.ChatListPage{}, err
	}

	hasMore := len(chats) > limit
	if hasMore {
		chats = chats[:limit]
	}
	lastMessages := make([]*post.Post, 0, len(chats))
	for i := range chats {
		if chats[i].LastMessage != nil {
			lastMessages = append(lastMessages, chats[i].LastMessage)
		}
	}
	if err := r.sanitizeMessagesForViewer(lastMessages, query.UserID); err != nil {
		return ports.ChatListPage{}, err
	}

	return ports.ChatListPage{Chats: chats, HasMore: hasMore}, nil
}

// GetChatsByUserIDWithCursor is retained for internal callers while sharing
// the same bounded implementation used by the production action.
func (r *ChatRepository) GetChatsByUserIDWithCursor(ctx context.Context, query ports.ChatListQuery) (ports.ChatListPage, error) {
	return r.ListChats(ctx, query)
}

func boundedRepositoryChatLimit(limit int) int {
	if limit <= 0 {
		return constants.DEFAULT_LIMIT
	}
	if limit > constants.MAXIMUM_LIMIT {
		return constants.MAXIMUM_LIMIT
	}
	return limit
}

func (r *ChatRepository) GetPrivateChatBetweenUsers(fromUser, toUser uuid.UUID) (*chat.Chat, error) {
	var existing *chat.Chat
	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := authorizePrivateChatPair(tx, toUser, fromUser); err != nil {
			return err
		}
		var err error
		existing, err = (&ChatRepository{db: tx}).readPrivateChat(fromUser, toUser)
		return err
	})
	return existing, err
}

func (r *ChatRepository) readPrivateChat(peer, viewer uuid.UUID) (*chat.Chat, error) {
	var room chat.Chat
	err := r.privateChatBetweenUsersQuery(peer, viewer, time.Now()).First(&room).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, chat.ErrChatNotFound
	}
	if err != nil {
		return nil, err
	}
	var member *chat.ChatParticipant
	for i := range room.Participants {
		if room.Participants[i].UserID == viewer {
			member = &room.Participants[i]
			break
		}
	}
	if member == nil {
		return nil, chat.ErrNotParticipant
	}
	// A chat opened from a profile has the same visibility, expiry and
	// deletion rules as the message list. Do not mark anything read yet.
	page := ports.ChatMessageListQuery{UserID: viewer, ChatID: room.ID}
	if err := r.chatMessagesPageQuery(r.db.Statement.Context, page, member.ClearedAt).
		Limit(constants.DEFAULT_LIMIT).Find(&room.Messages).Error; err != nil {
		return nil, err
	}
	for i, j := 0, len(room.Messages)-1; i < j; i, j = i+1, j-1 {
		room.Messages[i], room.Messages[j] = room.Messages[j], room.Messages[i]
	}
	if err := r.sanitizeMessagesForViewer(postPointers(room.Messages), viewer); err != nil {
		return nil, err
	}
	return &room, nil
}

func (r *ChatRepository) privateChatBetweenUsersQuery(fromUser, toUser uuid.UUID, _ time.Time) *gorm.DB {
	return r.db.
		Joins("JOIN chat_participants cp1 ON cp1.chat_id = chats.id AND cp1.left_at IS NULL").
		Joins("JOIN chat_participants cp2 ON cp2.chat_id = chats.id AND cp2.left_at IS NULL").
		Where("chats.type = ?", chat.ChatTypePrivate).
		Where("cp1.user_id = ?", fromUser).
		Where("cp2.user_id = ?", toUser).
		Where("chats.deleted_at IS NULL").
		Preload("Avatar", chatMediaReadScope).Preload("Avatar.File", chatAvatarFileReadScope).
		Preload("Participants", "left_at IS NULL").
		Preload("Participants.User", chatUserReadScope).
		Preload("Participants.User.Avatar", chatMediaReadScope).
		Preload("Participants.User.Avatar.File", chatAvatarFileReadScope)
}

func (r *ChatRepository) CreatePrivateChat(fromUser, toUser uuid.UUID) (*chat.Chat, error) {
	newChat := &chat.Chat{
		ID:          uuid.New(),
		Type:        chat.ChatTypePrivate,
		CreatorID:   fromUser,
		Title:       &utils.LocalizedString{"en": "Private Chat"},
		Description: &utils.LocalizedString{"en": "A private chat is a secure, invite-only conversation between selected participants."},
		Participants: []chat.ChatParticipant{
			{ID: uuid.New(), UserID: fromUser, JoinedAt: time.Now().UTC()},
			{ID: uuid.New(), UserID: toUser, JoinedAt: time.Now().UTC()},
		},
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}

	err := r.db.Transaction(func(tx *gorm.DB) error {
		if err := authorizePrivateChatPair(tx, fromUser, toUser); err != nil {
			return err
		}
		// Two simultaneous starts may both have missed the initial lookup.
		existing, err := (&ChatRepository{db: tx}).readPrivateChat(toUser, fromUser)
		if err == nil {
			newChat = existing
			return nil
		}
		if !errors.Is(err, chat.ErrChatNotFound) {
			return err
		}
		return tx.Create(newChat).Error
	})
	if err != nil {
		return nil, err
	}
	return newChat, nil
}

func (r *ChatRepository) SendTypingEvent(chatID, userID uuid.UUID, _ bool) error {
	return r.db.Transaction(func(tx *gorm.DB) error {
		return authorizeActiveDelivery(tx, chatID, userID)
	})
}

func (r *ChatRepository) AddMessageToChat(ctx context.Context, values map[string][]string, files []*domainmedia.UploadedFile, author *models.User) (createdPost *post.Post, retErr error) {
	if author == nil {
		return nil, chat.ErrNotParticipant
	}
	// Clone form values before removing server-owned attribution.
	sanitized := make(map[string][]string, len(values))
	for key, value := range values {
		sanitized[key] = value
	}
	if raw := values["extras"]; len(raw) > 0 {
		var extras map[string]json.RawMessage
		if json.Unmarshal([]byte(raw[0]), &extras) == nil && extras != nil {
			delete(extras, "forwarded_from")
			encoded, _ := json.Marshal(extras)
			sanitized["extras"] = []string{string(encoded)}
		}
	}
	values = sanitized
	if err := validateMessageForm(values, files); err != nil {
		return nil, err
	}
	replyID, err := chat.ParseReplyID(values["reply_to"])
	if err != nil {
		return nil, err
	}

	type PostForm struct {
		ChatID string `form:"chat_id"`
	}
	decoder := form.NewDecoder()
	postForm := PostForm{}

	if err := decoder.Decode(&postForm, values); err != nil {
		fmt.Println("Form decode error:", err)
		return nil, err
	}

	chatID, err := uuid.Parse(postForm.ChatID)
	if err != nil {
		return nil, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	createdMediaPaths := make([]string, 0, len(files))
	committed := false
	defer func() {
		if committed {
			return
		}
		cleanupErr := cleanupStoredUploads(createdMediaPaths)
		if recovered := recover(); recovered != nil {
			if cleanupErr != nil {
				helpers.Error("chat message rollback media cleanup error: %v", cleanupErr)
			}
			panic(recovered)
		}
		retErr = errors.Join(retErr, cleanupErr)
	}()

	var creation *contentablePostCreation
	retErr = r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		_, participant, err := loadDeliveryScope(tx, author, chatID)
		if err != nil {
			return err
		}
		var reply *post.Post
		if replyID != nil {
			reply, err = loadChatMutationMessage(tx, chatID, *replyID)
			if err != nil {
				return chat.ErrInvalidReply
			}
			if reply.ViewOnce || reply.ExpiresInSeconds != nil {
				return chat.ErrInvalidReply
			}
			var visible post.Post
			if err := visibleChatMessages(tx.Where("posts.id = ?", *replyID), author.ID, participant.ClearedAt).Take(&visible).Error; err != nil {
				return chat.ErrInvalidReply
			}
		}

		creation, err = r.postRepo.transactionScoped(tx).createContentablePostInTransaction(
			ctx,
			values,
			files,
			author,
			string(post.PostKindChat),
			&chatID,
			&createdMediaPaths,
		)
		if err != nil {
			return err
		}
		message := creation.post
		if reply != nil {
			message.ParentID = &reply.ID
			message.Parent = reply
			if err := tx.Model(message).Update("parent_id", reply.ID).Error; err != nil {
				return err
			}
		}
		if message.ScheduledAt != nil {
			// Published later by PublishScheduledMessages, which then updates
			// the chat preview and unread counts.
			return nil
		}
		if err := restoreChatVisibilityForParticipants(tx, chatID); err != nil {
			return err
		}
		if result := tx.Model(&chat.Chat{}).
			Where("id = ?", chatID).
			Updates(map[string]interface{}{
				"last_message_id":        message.ID,
				"last_message_timestamp": message.CreatedAt,
			}); result.Error != nil {
			return result.Error
		} else if result.RowsAffected != 1 {
			return chat.ErrChatNotFound
		}

		return tx.Model(&chat.ChatParticipant{}).
			Where("chat_id = ? AND user_id <> ? AND left_at IS NULL", chatID, author.ID).
			Update("unread_count", gorm.Expr("unread_count + ?", 1)).Error
	})
	if retErr != nil {
		return nil, retErr
	}
	committed = true

	chatPost := creation.post
	chatPost.Author = *author
	clientID := chatPost.ClientID
	if hydrated, err := r.postRepo.GetPostByIDIncludingUnpublished(chatPost.ID); err == nil {
		chatPost = hydrated
		chatPost.ClientID = clientID
	} else {
		helpers.Error("hydrate committed chat message %s: %v", chatPost.ID, err)
	}

	if chatPost.ScheduledAt != nil {
		return chatPost, nil
	}
	newMessageNotification := fmt.Sprintf("You received a new message from %s. Click to read.", author.UserName)
	err = r.NotifyChatParticipants(ctx, chatID, *author, "New Message", newMessageNotification)
	if err != nil {
		fmt.Println("Error notifying chat participants:", err)
	}
	// The message and its chat metadata are already committed. Notification is
	// an external best-effort side effect and must not make the client retry a
	// successful send (which would duplicate the message).
	return chatPost, nil
}

// restoreChatVisibilityForParticipants makes a private chat visible again
// after a new message. A per-user delete hides the conversation only until
// its next activity; a delete-for-all flag is intentionally left untouched.
func restoreChatVisibilityForParticipants(tx *gorm.DB, chatID uuid.UUID) error {
	if tx == nil || chatID == uuid.Nil {
		return nil
	}
	chatEngagementIDs := repositorySubquery(tx).Model(&models.Engagement{}).
		Select("id").Where("contentable_id = ? AND contentable_type = ?", chatID, models.EngagementContentableTypeChat)
	participantIDs := repositorySubquery(tx).Model(&chat.ChatParticipant{}).
		Select("user_id").Where("chat_id = ?", chatID)
	return tx.Where("engagement_id IN (?) AND kind = ? AND engager_id IN (?)",
		chatEngagementIDs, models.EngagementKindChatDeletedForMe, participantIDs).
		Delete(&models.EngagementDetail{}).Error
}

func authenticatedChatUser(authUser *models.User, userID uuid.UUID) bool {
	return authUser != nil && authUser.ID != uuid.Nil && authUser.ID == userID
}

func loadChatMutationScope(tx *gorm.DB, authUser *models.User, chatID uuid.UUID) (*chat.Chat, *chat.ChatParticipant, error) {
	if tx == nil || authUser == nil || authUser.ID == uuid.Nil || chatID == uuid.Nil {
		return nil, nil, chat.ErrNotParticipant
	}

	var chatEntity chat.Chat
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("id = ?", chatID).
		Take(&chatEntity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, chat.ErrChatNotFound
	}
	if err != nil {
		return nil, nil, err
	}
	var participant chat.ChatParticipant
	err = tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where("chat_id = ? AND user_id = ? AND left_at IS NULL", chatID, authUser.ID).
		Take(&participant).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, chat.ErrNotParticipant
	}
	if err != nil {
		return nil, nil, err
	}

	return &chatEntity, &participant, nil
}

func loadChatMutationMessage(tx *gorm.DB, chatID, messageID uuid.UUID) (*post.Post, error) {
	if tx == nil || chatID == uuid.Nil || messageID == uuid.Nil {
		return nil, chat.ErrMessageNotFound
	}
	var message post.Post
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Where(
			"id = ? AND post_kind = ? AND contentable_type = ? AND contentable_id = ?",
			messageID,
			post.PostKindMessage,
			post.PostKindChat,
			chatID,
		).
		Take(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, chat.ErrMessageNotFound
	}
	if err != nil {
		return nil, err
	}
	return &message, nil
}

func (r *ChatRepository) withChatVisibilityMutation(ctx context.Context, mutation func(*gorm.DB) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if r.db.Name() != "postgres" {
		fallbackEngagementViewLock.Lock()
		defer fallbackEngagementViewLock.Unlock()
	}
	return r.db.WithContext(ctx).Transaction(mutation)
}

func chatVisibilityDedupeKey(kind models.EngagementKind, contentableType models.EngagementContentableType, contentableID, actorID uuid.UUID, global bool) string {
	scope := actorID.String()
	if global {
		scope = "global"
	}
	return fmt.Sprintf("chat-visibility:%s:%s:%s:%s", contentableType, contentableID, kind, scope)
}

func addChatVisibilityFlag(
	tx *gorm.DB,
	actorID, ownerID uuid.UUID,
	kind models.EngagementKind,
	contentableID uuid.UUID,
	contentableType models.EngagementContentableType,
	global bool,
) (bool, error) {
	if tx == nil || actorID == uuid.Nil || ownerID == uuid.Nil || contentableID == uuid.Nil {
		return false, constants.ErrChatVisibilityIdentifiersRequired
	}
	if tx.Name() == "postgres" {
		if err := lockViewAggregate(tx, engagementAggregateLockKey(contentableType, contentableID)).Error; err != nil {
			return false, err
		}
	}
	aggregate, err := loadOrCreateEngagementAggregate(tx, contentableID, contentableType)
	if err != nil {
		return false, err
	}

	existing := tx.Model(&models.EngagementDetail{}).
		Where("engagement_id = ? AND kind = ?", aggregate.ID, kind)
	if !global {
		existing = existing.Where("engager_id = ?", actorID)
	}
	var count int64
	if err := existing.Count(&count).Error; err != nil {
		return false, err
	}
	if count > 0 {
		return false, nil
	}

	now := time.Now().UTC()
	dedupeKey := chatVisibilityDedupeKey(kind, contentableType, contentableID, actorID, global)
	detail := models.EngagementDetail{
		ID: uuid.New(), EngagementID: aggregate.ID, DedupeKey: &dedupeKey,
		EngagerID: actorID, EngageeID: ownerID, Kind: kind,
		CreatedAt: now, UpdatedAt: now,
	}
	if err := createEngagementDetailInTransaction(tx, &detail); err != nil {
		if errors.Is(err, errEngagementDetailAlreadyExists) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// clearPinnedMessage drops a deleted or expired message from the chat's
// pinned list and mirrors the newest remaining pin into pinned_msg_id.
func clearPinnedMessage(tx *gorm.DB, chatID, messageID uuid.UUID) error {
	var entity chat.Chat
	err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
		Select("id", "pinned_messages", "pinned_msg_id").
		Where("id = ?", chatID).
		Take(&entity).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if !entity.PinnedMessages.Contains(messageID) && (entity.PinnedMsgID == nil || *entity.PinnedMsgID != messageID) {
		return nil
	}
	return savePinnedMessages(tx, chatID, entity.PinnedMessages.Without(messageID))
}

func savePinnedMessages(tx *gorm.DB, chatID uuid.UUID, list chat.PinnedMessageList) error {
	updates := map[string]interface{}{
		"pinned_messages": list,
		"pinned_msg_id":   nil,
		"pinned_by_id":    nil,
	}
	if latest := list.Latest(); latest != nil {
		updates["pinned_msg_id"] = latest.MessageID
		updates["pinned_by_id"] = latest.PinnedByID
	}
	return tx.Model(&chat.Chat{}).Where("id = ?", chatID).Updates(updates).Error
}

func hasGlobalMessageDeletionFlag(tx *gorm.DB, messageID uuid.UUID) (bool, error) {
	var count int64
	err := tx.Model(&models.EngagementDetail{}).
		Joins("JOIN engagements e ON e.id = engagement_details.engagement_id").
		Where(
			"e.contentable_id = ? AND e.contentable_type = ? AND engagement_details.kind = ?",
			messageID,
			models.EngagementContentableTypeMessage,
			models.EngagementKindMessageDeletedForAll,
		).
		Count(&count).Error
	return count > 0, err
}

func (r *ChatRepository) PinMessage(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	if !authenticatedChatUser(authUser, userID) {
		return chat.ErrNotParticipant
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		entity, _, err := loadDeliveryScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		if _, err := loadChatMutationMessage(tx, chatID, messageID); err != nil {
			return err
		}
		return savePinnedMessages(tx, chatID, entity.PinnedMessages.With(messageID, authUser.ID, time.Now()))
	})
}

func (r *ChatRepository) UnpinMessage(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	if !authenticatedChatUser(authUser, userID) {
		return chat.ErrNotParticipant
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		entity, _, err := loadDeliveryScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		if _, err := loadChatMutationMessage(tx, chatID, messageID); err != nil {
			return err
		}
		return savePinnedMessages(tx, chatID, entity.PinnedMessages.Without(messageID))
	})
}

// ListPinnedMessages returns the chat's pinned messages the viewer may still
// see (deletions, cleared history and expiry apply), oldest pin first.
func (r *ChatRepository) ListPinnedMessages(ctx context.Context, userID, chatID uuid.UUID) ([]post.Post, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var participant chat.ChatParticipant
	if err := r.activeParticipantQuery(ctx, chatID, userID).Take(&participant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, chat.ErrNotParticipant
		}
		return nil, err
	}
	var entity chat.Chat
	if err := r.db.WithContext(ctx).Select("id", "pinned_messages").Where("id = ?", chatID).Take(&entity).Error; err != nil {
		return nil, err
	}
	ids := entity.PinnedMessages.IDs()
	if len(ids) == 0 {
		return []post.Post{}, nil
	}
	var found []post.Post
	err := preloadChatMessageRelations(
		r.messagesByChatIDQuery(userID, chatID, participant.ClearedAt).WithContext(ctx).Where("posts.id IN ?", ids),
		time.Now(), userID, participant.ClearedAt,
	).Find(&found).Error
	if err != nil {
		return nil, err
	}
	byID := make(map[uuid.UUID]post.Post, len(found))
	for _, message := range found {
		byID[message.ID] = message
	}
	ordered := make([]post.Post, 0, len(found))
	for _, id := range ids {
		if message, ok := byID[id]; ok {
			ordered = append(ordered, message)
		}
	}
	if err := r.sanitizeMessagesForViewer(postPointers(ordered), userID); err != nil {
		return nil, err
	}
	return ordered, nil
}

func cancelPendingDelivery(tx *gorm.DB, actor uuid.UUID, message *post.Post) error {
	if actor != message.AuthorID {
		return chat.ErrMessageNotFound
	}
	// Unsent messages have no recipient state or unread count to adjust.
	return tx.Where("id = ? AND author_id = ? AND scheduled_at IS NOT NULL", message.ID, actor).Delete(&post.Post{}).Error
}

func (r *ChatRepository) DeleteMessageForUser(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	if !authenticatedChatUser(authUser, userID) {
		return chat.ErrNotParticipant
	}
	return r.withChatVisibilityMutation(ctx, func(tx *gorm.DB) error {
		if _, _, err := loadChatMutationScope(tx, authUser, chatID); err != nil {
			return err
		}
		message, err := loadChatMutationMessage(tx, chatID, messageID)
		if err != nil {
			return err
		}
		if message.ScheduledAt != nil {
			return cancelPendingDelivery(tx, authUser.ID, message)
		}
		_, err = addChatVisibilityFlag(tx, authUser.ID, message.AuthorID, models.EngagementKindMessageDeletedForMe, message.ID, models.EngagementContentableTypeMessage, false)
		return err
	})
}

func (r *ChatRepository) DeleteMessageForAll(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	if !authenticatedChatUser(authUser, userID) {
		return chat.ErrNotParticipant
	}
	return r.withChatVisibilityMutation(ctx, func(tx *gorm.DB) error {
		chatEntity, participant, err := loadChatMutationScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		message, err := loadChatMutationMessage(tx, chatID, messageID)
		if err != nil {
			return err
		}
		if message.ScheduledAt != nil {
			return cancelPendingDelivery(tx, authUser.ID, message)
		}
		if !chatEntity.CanDeleteMessage(authUser.ID, message.AuthorID, authUser.UserRole, participant.Role) {
			return chat.ErrPermissionDenied
		}
		created, err := addChatVisibilityFlag(tx, authUser.ID, message.AuthorID, models.EngagementKindMessageDeletedForAll, message.ID, models.EngagementContentableTypeMessage, true)
		if err != nil {
			return err
		}
		if err := clearPinnedMessage(tx, chatID, message.ID); err != nil {
			return err
		}
		if created {
			if err := decrementExpiredMessageUnread(tx, chatID, message.AuthorID, message.CreatedAt).Error; err != nil {
				return err
			}
		}
		return refreshChatLastMessage(tx, chatID, time.Now().UTC())
	})
}

func (r *ChatRepository) DeleteChatForUser(ctx context.Context, authUser *models.User, chatID, userID uuid.UUID) error {
	if !authenticatedChatUser(authUser, userID) {
		return chat.ErrNotParticipant
	}
	return r.withChatVisibilityMutation(ctx, func(tx *gorm.DB) error {
		chatEntity, _, err := loadChatMutationScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		_, err = addChatVisibilityFlag(tx, authUser.ID, chatEntity.CreatorID, models.EngagementKindChatDeletedForMe, chatEntity.ID, models.EngagementContentableTypeChat, false)
		return err
	})
}

func (r *ChatRepository) DeleteChatForAll(ctx context.Context, authUser *models.User, chatID uuid.UUID) error {
	if authUser == nil {
		return chat.ErrNotParticipant
	}
	return r.withChatVisibilityMutation(ctx, func(tx *gorm.DB) error {
		chatEntity, participant, err := loadChatMutationScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		if !chatEntity.CanModerate(authUser.ID, authUser.UserRole, participant.Role) {
			return chat.ErrPermissionDenied
		}
		_, err = addChatVisibilityFlag(tx, authUser.ID, chatEntity.CreatorID, models.EngagementKindChatDeletedForAll, chatEntity.ID, models.EngagementContentableTypeChat, true)
		return err
	})
}

func (r *ChatRepository) DeleteChat(ctx context.Context, authUser *models.User, chatID, userID uuid.UUID) error {
	// The public action is documented as deleting a chat for the authenticated
	// user; keep it as an idempotent visibility mutation, not a physical delete.
	return r.DeleteChatForUser(ctx, authUser, chatID, userID)
}

func (r *ChatRepository) DeleteMessage(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	if !authenticatedChatUser(authUser, userID) {
		return chat.ErrNotParticipant
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		chatEntity, participant, err := loadChatMutationScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		message, err := loadChatMutationMessage(tx, chatID, messageID)
		if err != nil {
			return err
		}
		if !chatEntity.CanDeleteMessage(authUser.ID, message.AuthorID, authUser.UserRole, participant.Role) {
			return chat.ErrPermissionDenied
		}
		alreadyHiddenForAll, err := hasGlobalMessageDeletionFlag(tx, message.ID)
		if err != nil {
			return err
		}
		result := tx.
			Where("id = ? AND post_kind = ? AND contentable_type = ? AND contentable_id = ?", messageID, post.PostKindMessage, post.PostKindChat, chatID).
			Delete(&post.Post{})
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return chat.ErrMessageNotFound
		}
		if err := clearPinnedMessage(tx, chatID, message.ID); err != nil {
			return err
		}
		if !alreadyHiddenForAll {
			if err := decrementExpiredMessageUnread(tx, chatID, message.AuthorID, message.CreatedAt).Error; err != nil {
				return err
			}
		}
		return refreshChatLastMessage(tx, chatID, time.Now().UTC())
	})
}

func (r *ChatRepository) NotifyChatParticipants(ctx context.Context, chatId uuid.UUID, author models.User, messageTitle, messageText string) error {

	// Katılımcıları ve user ilişkisini preload ile çek
	var participants []chat.ChatParticipant
	err := r.db.WithContext(ctx).Preload("User").
		Where("chat_id = ? AND user_id <> ? AND left_at IS NULL AND COALESCE(is_muted, false) = false", chatId, author.ID).
		Find(&participants).Error
	if err != nil {
		return err
	}

	// Her katılımcıya bildirim gönder
	for _, participant := range participants {
		user := participant.User
		if user.ID == uuid.Nil {
			fmt.Printf("User data missing for participant %s\n", participant.ID)
			continue
		}

		payload := notifications.NotificationPayload{
			Title: messageTitle,
			Body:  messageText,
			// diğer alanlar eklenecekse ekle
		}

		err := r.notificationRepo.SendNotificationToUser(ctx, author, user, notifications.NotificationTypeChatMessage, messageTitle, messageText, payload)
		if err != nil {
			fmt.Printf("Bildirim gönderilemedi user %s: %v\n", user.ID, err)
		}
	}

	return nil
}

func (r *ChatRepository) GetMessagesByChatID(userID uuid.UUID, chatID uuid.UUID) ([]post.Post, error) {
	page, err := r.ListChatMessages(context.Background(), ports.ChatMessageListQuery{
		UserID: userID,
		ChatID: chatID,
		Limit:  constants.DEFAULT_LIMIT,
	})
	return page.Messages, err
}

func (r *ChatRepository) messagesByChatIDQuery(userID uuid.UUID, chatID uuid.UUID, clearedAt *time.Time) *gorm.DB {
	query := r.db.Model(&post.Post{}).
		Where("posts.post_kind = ? AND posts.contentable_type = ? AND posts.contentable_id = ?", post.PostKindMessage, post.PostKindChat, chatID).
		Where("(posts.expires_at IS NULL OR posts.expires_at > ?)", time.Now())
	return visibleChatMessages(query, userID, clearedAt)
}

// Lists, quoted parents and explicit opens must enforce the same deletion and
// history boundary for the authenticated recipient.
func visibleChatMessages(query *gorm.DB, userID uuid.UUID, clearedAt *time.Time) *gorm.DB {
	// Scheduled messages join the chat only once they are published.
	query = query.Where("posts.scheduled_at IS NULL")
	query = query.Where("posts.id NOT IN (?)", deletedChatContentIDs(query, models.EngagementContentableTypeMessage,
		userID, models.EngagementKindMessageDeletedForMe, models.EngagementKindMessageDeletedForAll))
	if clearedAt != nil {
		query = query.Where("posts.created_at > ?", *clearedAt)
	}

	return query
}

func preloadChatMessageRelations(db *gorm.DB, now time.Time, viewer uuid.UUID, clearedAt *time.Time) *gorm.DB {
	return db.
		Preload("Author", chatUserReadScope).
		Preload("Parent", func(parent *gorm.DB) *gorm.DB {
			return visibleChatMessages(activeMessageScope(now)(parent), viewer, clearedAt)
		}).
		Preload("Location").
		Preload("Parent.Author", chatUserReadScope).
		Preload("Parent.Author.Avatar", chatMediaReadScope).
		Preload("Parent.Author.Avatar.File", chatAvatarFileReadScope).
		Preload("Parent.Attachments", chatAttachmentMediaReadScope).
		Preload("Parent.Attachments.File", chatAttachmentFileReadScope).
		Preload("Author.Avatar", chatMediaReadScope).
		Preload("Author.Avatar.File", chatAvatarFileReadScope).
		Preload("Attachments", chatAttachmentMediaReadScope).
		Preload("Attachments.File", chatAttachmentFileReadScope)
}

func (r *ChatRepository) chatMessagesPageQuery(ctx context.Context, query ports.ChatMessageListQuery, clearedAt *time.Time) *gorm.DB {
	if ctx == nil {
		ctx = context.Background()
	}
	db := r.messagesByChatIDQuery(query.UserID, query.ChatID, clearedAt).WithContext(ctx)
	if query.Cursor != nil {
		db = db.Where("posts.public_id < ?", query.Cursor.PublicID)
	}
	return preloadChatMessageRelations(db, time.Now(), query.UserID, clearedAt).
		Order("posts.public_id DESC")
}

func (r *ChatRepository) ListChatMessages(ctx context.Context, query ports.ChatMessageListQuery) (ports.ChatMessageListPage, error) {
	limit := boundedRepositoryChatLimit(query.Limit)
	query.Limit = limit
	if ctx == nil {
		ctx = context.Background()
	}

	var participant chat.ChatParticipant
	if err := r.activeParticipantQuery(ctx, query.ChatID, query.UserID).Take(&participant).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return ports.ChatMessageListPage{}, chat.ErrNotParticipant
		}
		return ports.ChatMessageListPage{}, err
	}

	var messages []post.Post
	err := r.chatMessagesPageQuery(ctx, query, participant.ClearedAt).
		Limit(limit + 1).
		Find(&messages).Error

	if err != nil {
		return ports.ChatMessageListPage{}, err
	}
	hasMore := len(messages) > limit
	if hasMore {
		messages = messages[:limit]
	}
	for left, right := 0, len(messages)-1; left < right; left, right = left+1, right-1 {
		messages[left], messages[right] = messages[right], messages[left]
	}
	if err := r.sanitizeMessagesForViewer(postPointers(messages), query.UserID); err != nil {
		return ports.ChatMessageListPage{}, err
	}

	now := time.Now()
	err = r.db.WithContext(ctx).Model(&chat.ChatParticipant{}).
		Where("chat_id = ? AND user_id = ? AND left_at IS NULL", query.ChatID, query.UserID).
		Updates(map[string]interface{}{
			"unread_count": 0,
			"last_read_at": now,
		}).Error

	if err != nil {
		return ports.ChatMessageListPage{}, err
	}
	return ports.ChatMessageListPage{Messages: messages, HasMore: hasMore}, nil
}

// GetMessagesByChatIDWithCursor is retained for internal callers while
// sharing the bounded and deletion-aware production implementation.
func (r *ChatRepository) GetMessagesByChatIDWithCursor(ctx context.Context, query ports.ChatMessageListQuery) (ports.ChatMessageListPage, error) {
	return r.ListChatMessages(ctx, query)
}

// OpenMessage atomically starts the global expiry window on the first open
// and records authorization per recipient. View-once media is returned as
// base64 exactly once per recipient; its media row and physical file remain.
func (r *ChatRepository) OpenMessage(ctx context.Context, authUser *models.User, chatID, messageID uuid.UUID, now time.Time) (*chat.OpenMessageResult, error) {
	if authUser == nil {
		return nil, chat.ErrNotParticipant
	}

	var result *chat.OpenMessageResult
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var participant chat.ChatParticipant
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("chat_id = ? AND user_id = ? AND left_at IS NULL", chatID, authUser.ID).
			Take(&participant).Error; errors.Is(err, gorm.ErrRecordNotFound) {
			return chat.ErrNotParticipant
		} else if err != nil {
			return err
		}

		var message post.Post
		err := tx.
			Clauses(clause.Locking{Strength: "UPDATE"}).
			Where("id = ? AND post_kind = ? AND contentable_type = ? AND contentable_id = ?", messageID, post.PostKindMessage, post.PostKindChat, chatID).
			Preload("Author").
			Preload("Attachments").
			Preload("Attachments.File").
			First(&message).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return chat.ErrMessageNotFound
		}
		if err != nil {
			return err
		}
		// Check after locking the message: a deletion that committed while we
		// waited for its lock must be visible before consuming its contents.
		var visible int64
		if err := visibleChatMessages(tx.Model(&post.Post{}).Where("posts.id = ?", message.ID), authUser.ID, participant.ClearedAt).
			Count(&visible).Error; err != nil {
			return err
		}
		if visible == 0 {
			return chat.ErrMessageNotFound
		}
		if message.AuthorID == authUser.ID && !message.ViewOnce {
			return chat.ErrAuthorCannotOpen
		}
		if message.ExpiresAt != nil && !message.ExpiresAt.After(now) {
			return chat.ErrMessageExpired
		}
		if !message.ViewOnce && message.ExpiresInSeconds == nil {
			return chat.ErrNotDisappearing
		}

		disappearing := message.ViewOnce || message.ExpiresInSeconds != nil
		alreadyViewed := false
		if disappearing {
			var count int64
			if err := tx.Model(&models.EngagementDetail{}).
				Joins("JOIN engagements ON engagements.id = engagement_details.engagement_id").
				Where("engagements.contentable_id = ? AND engagements.contentable_type = ?", message.ID, models.EngagementContentableTypeMessage).
				Where("engagement_details.kind = ? AND engagement_details.engager_id = ?", models.EngagementKindChatMessageOpened, authUser.ID).
				Count(&count).Error; err != nil {
				return err
			}
			alreadyViewed = count > 0
			if message.ViewOnce && alreadyViewed {
				return chat.ErrMessageAlreadySeen
			}
		}

		var openedMedia *chat.OpenedMedia
		if message.ViewOnce {
			if len(message.Attachments) != 1 || message.Attachments[0] == nil || !isImageFile(message.Attachments[0].File.MimeType, message.Attachments[0].File.Name) {
				return chat.ErrInvalidViewOnce
			}
			attachment := message.Attachments[0]
			data, err := readChatMedia(attachment.File.StoragePath)
			if err != nil {
				return constants.ErrViewOnceMediaReadFailed.Format(err)
			}
			openedMedia = &chat.OpenedMedia{
				ID: attachment.ID, Name: attachment.File.Name,
				MimeType:   attachment.File.MimeType,
				DataBase64: base64.StdEncoding.EncodeToString(data),
			}
		}

		// An author preview is read-only: no recipient receipt or expiry countdown.
		if message.AuthorID == authUser.ID {
			message.Attachments = nil
			result = &chat.OpenMessageResult{Message: &message, Media: openedMedia}
			return nil
		}

		if disappearing && !alreadyViewed {
			if _, err := addChatVisibilityFlag(
				tx,
				authUser.ID,
				message.AuthorID,
				models.EngagementKindChatMessageOpened,
				message.ID,
				models.EngagementContentableTypeMessage,
				false,
			); err != nil {
				return err
			}
		}

		if disappearing && message.OpenedAt == nil {
			updates := map[string]interface{}{"opened_at": now}
			message.OpenedAt = &now
			if message.ExpiresInSeconds != nil {
				expiresAt := now.Add(time.Duration(*message.ExpiresInSeconds) * time.Second)
				updates["expires_at"] = expiresAt
				message.ExpiresAt = &expiresAt
			}
			if err := tx.Model(&post.Post{}).Where("id = ?", message.ID).Updates(updates).Error; err != nil {
				return err
			}
		}

		if message.ViewOnce {
			message.Attachments = nil
			message.ViewedOnce = true
		}
		result = &chat.OpenMessageResult{Message: &message, Media: openedMedia}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

func (r *ChatRepository) dueMessagesQuery(tx *gorm.DB, now time.Time, limit int) *gorm.DB {
	return tx.Model(&post.Post{}).
		Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
		Where("post_kind = ?", post.PostKindMessage).
		Where("contentable_type = ? AND contentable_id IS NOT NULL", post.PostKindChat).
		Where("opened_at IS NOT NULL").
		Where("expires_at IS NOT NULL AND expires_at <= ?", now).
		Order("expires_at ASC").
		Limit(limit)
}

// refreshChatLastMessage recomputes the chat's cached last_message_id/
// last_message_timestamp after a mutation (delete, expiry) that may have
// removed the message those fields pointed to. This is routine cache
// maintenance, not a fix for corrupted data: any delete/expire can change
// which message is now the most recent survivor, so the cache must be
// recomputed from the current message set every time.
func refreshChatLastMessage(tx *gorm.DB, chatID uuid.UUID, now time.Time) error {
	var latest post.Post
	err := tx.
		Select("id", "created_at").
		Where("post_kind = ? AND contentable_type = ? AND contentable_id = ?", post.PostKindMessage, post.PostKindChat, chatID).
		Where("scheduled_at IS NULL").
		Where("(expires_at IS NULL OR expires_at > ?)", now).
		Where("posts.id NOT IN (?)", deletedChatContentIDs(tx, models.EngagementContentableTypeMessage,
			uuid.Nil, models.EngagementKindMessageDeletedForMe, models.EngagementKindMessageDeletedForAll)).
		Order("created_at DESC, public_id DESC").
		First(&latest).Error
	if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}

	updates := map[string]interface{}{
		"last_message_id":        nil,
		"last_message_timestamp": nil,
	}
	if err == nil {
		updates["last_message_id"] = latest.ID
		updates["last_message_timestamp"] = latest.CreatedAt
	}

	return tx.Model(&chat.Chat{}).
		Where("id = ?", chatID).
		Updates(updates).Error
}

func decrementExpiredMessageUnread(tx *gorm.DB, chatID, authorID uuid.UUID, messageCreatedAt time.Time) *gorm.DB {
	return tx.Model(&chat.ChatParticipant{}).
		Where("chat_id = ? AND user_id <> ? AND left_at IS NULL", chatID, authorID).
		Where("(last_read_at IS NULL OR last_read_at < ?)", messageCreatedAt).
		Where("(cleared_at IS NULL OR cleared_at < ?)", messageCreatedAt).
		UpdateColumn("unread_count", gorm.Expr("GREATEST(unread_count - 1, 0)"))
}

// ExpireMessages soft-deletes due chat messages in a lock-safe, idempotent
// batch. Attachments and their physical files are intentionally preserved.
func (r *ChatRepository) ExpireMessages(ctx context.Context, now time.Time, limit int) ([]chat.ExpiredMessage, error) {
	if limit <= 0 {
		limit = 100
	}

	expired := make([]chat.ExpiredMessage, 0, limit)
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var due []post.Post
		if err := r.dueMessagesQuery(tx, now, limit).
			Select("id", "contentable_id", "author_id", "expires_at", "created_at").
			Find(&due).Error; err != nil {
			return err
		}

		touchedChats := make(map[uuid.UUID]struct{})
		deleteSession := tx.Session(&gorm.Session{NowFunc: func() time.Time { return now }})

		for _, message := range due {
			if message.ContentableID == nil || message.ExpiresAt == nil {
				continue
			}
			alreadyHiddenForAll, err := hasGlobalMessageDeletionFlag(tx, message.ID)
			if err != nil {
				return err
			}

			result := deleteSession.
				Where("id = ? AND expires_at IS NOT NULL AND expires_at <= ?", message.ID, now).
				Delete(&post.Post{})
			if result.Error != nil {
				return result.Error
			}
			if result.RowsAffected == 0 {
				continue
			}

			chatID := *message.ContentableID
			touchedChats[chatID] = struct{}{}
			expired = append(expired, chat.ExpiredMessage{
				ChatID:    chatID,
				MessageID: message.ID,
				ExpiredAt: *message.ExpiresAt,
			})

			if err := clearPinnedMessage(tx, chatID, message.ID); err != nil {
				return err
			}
			if !alreadyHiddenForAll {
				if err := decrementExpiredMessageUnread(tx, chatID, message.AuthorID, message.CreatedAt).Error; err != nil {
					return err
				}
			}
		}

		for chatID := range touchedChats {
			if err := refreshChatLastMessage(tx, chatID, now); err != nil {
				return err
			}
		}

		return nil
	})
	if err != nil {
		return nil, err
	}

	return expired, nil
}

func (r *ChatRepository) GetUserChatIDsByUserPublicID(userPublicId int64) ([]uuid.UUID, error) {
	var chatIDs []uuid.UUID

	err := r.db.
		Table("chat_participants AS cp").
		Select("cp.chat_id").
		Joins("JOIN users u ON u.id = cp.user_id").
		Joins("JOIN chats c ON c.id = cp.chat_id").
		Where("u.public_id = ? AND u.deleted_at IS NULL AND cp.left_at IS NULL AND c.deleted_at IS NULL", userPublicId).
		Order("cp.id ASC").
		Scan(&chatIDs).Error

	if err != nil {
		log.Println("Hata:", err)
		return nil, err
	}

	return chatIDs, nil
}

func (r *ChatRepository) DeleteChatHistoryForUser(ctx context.Context, authUser *models.User, chatID uuid.UUID) error {
	if authUser == nil {
		return chat.ErrNotParticipant
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, _, err := loadChatMutationScope(tx, authUser, chatID); err != nil {
			return err
		}
		now := time.Now().UTC()
		return tx.Model(&chat.ChatParticipant{}).
			Where("chat_id = ? AND user_id = ? AND left_at IS NULL", chatID, authUser.ID).
			Updates(map[string]interface{}{
				"cleared_at":   now,
				"unread_count": 0,
				"last_read_at": now,
			}).Error
	})
}

func (r *ChatRepository) DeleteChatHistoryForAll(ctx context.Context, authUser *models.User, chatID uuid.UUID) error {
	if authUser == nil {
		return chat.ErrNotParticipant
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		chatEntity, participant, err := loadChatMutationScope(tx, authUser, chatID)
		if err != nil {
			return err
		}
		if !chatEntity.CanModerate(authUser.ID, authUser.UserRole, participant.Role) {
			return chat.ErrPermissionDenied
		}
		now := time.Now().UTC()
		return tx.Model(&chat.ChatParticipant{}).
			Where("chat_id = ?", chatID).
			Updates(map[string]interface{}{
				"cleared_at":   now,
				"unread_count": 0,
				"last_read_at": now,
			}).Error
	})
}

func (r *ChatRepository) MarkChatMessageRead(ctx context.Context, authUser *models.User, chatID uuid.UUID, messages []uuid.UUID) error {
	if authUser == nil {
		return chat.ErrNotParticipant
	}
	return r.withChatVisibilityMutation(ctx, func(tx *gorm.DB) error {
		if _, _, err := loadChatMutationScope(tx, authUser, chatID); err != nil {
			return err
		}

		seen := make(map[uuid.UUID]struct{}, len(messages))
		for _, messageID := range messages {
			if _, duplicate := seen[messageID]; duplicate {
				continue
			}
			seen[messageID] = struct{}{}
			message, err := loadChatMutationMessage(tx, chatID, messageID)
			if err != nil {
				return err
			}
			if _, err := addChatVisibilityFlag(
				tx,
				authUser.ID,
				message.AuthorID,
				models.EngagementKindChatMessageRead,
				message.ID,
				models.EngagementContentableTypeMessage,
				false,
			); err != nil {
				return err
			}
		}

		now := time.Now().UTC()
		return tx.Model(&chat.ChatParticipant{}).
			Where("chat_id = ? AND user_id = ? AND left_at IS NULL", chatID, authUser.ID).
			Updates(map[string]interface{}{
				"unread_count": 0,
				"last_read_at": now,
			}).Error
	})
}

// GetMessageReaders lists who has marked messageID as read, newest first.
// It is a plain read so it intentionally skips the row-locking mutation
// helpers used by MarkChatMessageRead.
func (r *ChatRepository) GetMessageReaders(ctx context.Context, authUser *models.User, chatID, messageID uuid.UUID, cursor *types.MatchListCursor, limit int) ([]models.EngagementDetail, *types.MatchListCursor, error) {
	if authUser == nil {
		return nil, nil, chat.ErrNotParticipant
	}
	if err := r.ensureActiveParticipant(ctx, chatID, authUser.ID); err != nil {
		return nil, nil, err
	}

	var message post.Post
	err := r.db.WithContext(ctx).
		Where("id = ? AND post_kind = ? AND contentable_type = ? AND contentable_id = ?",
			messageID, post.PostKindMessage, post.PostKindChat, chatID).
		Take(&message).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil, chat.ErrMessageNotFound
	}
	if err != nil {
		return nil, nil, err
	}

	var engagement models.Engagement
	err = r.db.WithContext(ctx).
		Where("contentable_id = ? AND contentable_type = ?", message.ID, models.EngagementContentableTypeMessage).
		First(&engagement).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return []models.EngagementDetail{}, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}

	query := r.db.WithContext(ctx).Model(&models.EngagementDetail{}).
		Where("engagement_details.engagement_id = ? AND engagement_details.kind = ?", engagement.ID, models.EngagementKindChatMessageRead)
	return engagementDetailsPage(query, cursor, limit)
}

// Deleted content is selected through its aggregate so other engagement kinds
// cannot hide chats or messages accidentally.
func deletedChatContentIDs(db *gorm.DB, contentType models.EngagementContentableType, viewer uuid.UUID, forMe, forAll models.EngagementKind) *gorm.DB {
	kinds := repositorySubquery(db).Where("kind = ?", forAll)
	if viewer != uuid.Nil {
		kinds = kinds.Or(repositorySubquery(db).Where("kind = ? AND engager_id = ?", forMe, viewer))
	}
	details := repositorySubquery(db).Model(&models.EngagementDetail{}).Select("engagement_id").Where(kinds)
	return repositorySubquery(db).Model(&models.Engagement{}).Select("contentable_id").
		Where("contentable_type = ?", contentType).Where("id IN (?)", details)
}

// ListScheduledMessages returns the author's not yet published messages in a
// chat, soonest first (Telegram "Scheduled Messages").
func (r *ChatRepository) ListScheduledMessages(ctx context.Context, userID, chatID uuid.UUID) ([]post.Post, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := r.ensureActiveParticipant(ctx, chatID, userID); err != nil {
		return nil, err
	}
	query := r.db.WithContext(ctx).Model(&post.Post{}).
		Where("posts.post_kind = ? AND posts.contentable_type = ? AND posts.contentable_id = ?", post.PostKindMessage, post.PostKindChat, chatID).
		Where("posts.author_id = ? AND posts.scheduled_at IS NOT NULL", userID).
		Where("posts.id NOT IN (?)", deletedChatContentIDs(r.db, models.EngagementContentableTypeMessage,
			userID, models.EngagementKindMessageDeletedForMe, models.EngagementKindMessageDeletedForAll))
	var messages []post.Post
	if err := preloadChatMessageRelations(query, time.Now(), userID, nil).
		Order("posts.scheduled_at ASC").
		Find(&messages).Error; err != nil {
		return nil, err
	}
	if err := r.sanitizeMessagesForViewer(postPointers(messages), userID); err != nil {
		return nil, err
	}
	return messages, nil
}

// SendScheduledNow moves the author's scheduled message to now; the next
// publish sweep delivers it.
func (r *ChatRepository) SendScheduledNow(ctx context.Context, author *models.User, chatID, messageID uuid.UUID) error {
	if author == nil {
		return chat.ErrNotParticipant
	}
	return r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if _, _, err := loadDeliveryScope(tx, author, chatID); err != nil {
			return err
		}
		result := tx.Model(&post.Post{}).
			Where("id = ? AND contentable_id = ? AND author_id = ? AND scheduled_at IS NOT NULL AND post_kind = ? AND contentable_type = ?", messageID, chatID, author.ID, post.PostKindMessage, post.PostKindChat).
			Update("scheduled_at", time.Now().UTC())
		if result.Error != nil {
			return result.Error
		}
		if result.RowsAffected == 0 {
			return chat.ErrMessageNotFound
		}
		return nil
	})
}

// PublishScheduledMessages delivers due scheduled messages: each gets a new
// public id and timestamp so it lands at the end of the history, and the chat
// preview and recipients' unread counts follow as for a normal send.
func (r *ChatRepository) PublishScheduledMessages(ctx context.Context, now time.Time, limit int) ([]post.Post, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var published []uuid.UUID
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var due []post.Post
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE", Options: "SKIP LOCKED"}).
			Where("post_kind = ? AND contentable_type = ? AND scheduled_at IS NOT NULL AND scheduled_at <= ?", post.PostKindMessage, post.PostKindChat, now).
			Where("posts.id NOT IN (?)", deletedChatContentIDs(tx, models.EngagementContentableTypeMessage, uuid.Nil, models.EngagementKindMessageDeletedForMe, models.EngagementKindMessageDeletedForAll)).
			Order("scheduled_at ASC").
			Limit(limit).
			Find(&due).Error; err != nil {
			return err
		}
		for _, message := range due {
			if message.ContentableID == nil {
				continue
			}
			if err := authorizeActiveDelivery(tx, *message.ContentableID, message.AuthorID); err != nil {
				// A rejected delivery must not reappear after a later unblock.
				// Transient database errors leave the batch intact for retry.
				if !errors.Is(err, chat.ErrPermissionDenied) && !errors.Is(err, chat.ErrNotParticipant) {
					return err
				}
				if err := tx.Where("id = ? AND scheduled_at IS NOT NULL", message.ID).Delete(&post.Post{}).Error; err != nil {
					return err
				}
				continue
			}
			at := now.UTC()
			if err := tx.Model(&post.Post{}).Where("id = ?", message.ID).Updates(map[string]interface{}{
				"scheduled_at": nil,
				"public_id":    r.Node().Generate().Int64(),
				"created_at":   at,
				"updated_at":   at,
			}).Error; err != nil {
				return err
			}
			chatID := *message.ContentableID
			if err := tx.Model(&chat.Chat{}).Where("id = ?", chatID).Updates(map[string]interface{}{
				"last_message_id":        message.ID,
				"last_message_timestamp": at,
			}).Error; err != nil {
				return err
			}
			if err := tx.Model(&chat.ChatParticipant{}).
				Where("chat_id = ? AND user_id <> ? AND left_at IS NULL", chatID, message.AuthorID).
				Update("unread_count", gorm.Expr("unread_count + ?", 1)).Error; err != nil {
				return err
			}
			published = append(published, message.ID)
		}
		return nil
	})
	if err != nil || len(published) == 0 {
		return nil, err
	}
	result := make([]post.Post, 0, len(published))
	for _, id := range published {
		hydrated, err := r.postRepo.GetPostByIDIncludingUnpublished(id)
		if err != nil {
			helpers.Error("hydrate published scheduled message %s: %v", id, err)
			continue
		}
		result = append(result, *hydrated)
		if hydrated.ContentableID != nil {
			text := fmt.Sprintf("You received a new message from %s. Click to read.", hydrated.Author.UserName)
			if err := r.NotifyChatParticipants(ctx, *hydrated.ContentableID, hydrated.Author, "New Message", text); err != nil {
				helpers.Error("notify scheduled message %s: %v", id, err)
			}
		}
	}
	return result, nil
}

func readChatMedia(storagePath string) ([]byte, error) {
	if !storage.IsRemote(storagePath) {
		return os.ReadFile(storagePath)
	}
	client, err := storage.FromEnv()
	if err != nil {
		return nil, err
	}
	var buffer bytes.Buffer
	if err := client.Download(context.Background(), storagePath, &buffer); err != nil {
		return nil, err
	}
	return buffer.Bytes(), nil
}
