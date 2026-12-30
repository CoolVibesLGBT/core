package repositories

import (
	domainuser "core/domain/user"
	"core/models"
	"core/models/chat"
	"errors"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Use the same pair lock as block/unblock so that a concurrent send cannot
// pass a permission check before a block and then commit after it.
func authorizePrivateChatPair(tx *gorm.DB, actor, peer uuid.UUID) error {
	if actor == uuid.Nil || peer == uuid.Nil || actor == peer {
		return chat.ErrPermissionDenied
	}
	if err := lockPrivatePhotoAccessPair(tx, actor, peer); err != nil {
		return err
	}
	err := ensureSocialInteractionAllowed(tx, actor, peer, domainuser.InteractionChat)
	if errors.Is(err, domainuser.ErrInteractionBlocked) || errors.Is(err, domainuser.ErrInteractionUnavailable) {
		return chat.ErrPermissionDenied
	}
	return err
}

// Membership grants access to existing history. Contacting a private peer
// requires a current permission check, including for an existing chat.
func authorizeRoomDelivery(tx *gorm.DB, room *chat.Chat, actor uuid.UUID) error {
	if tx == nil || room == nil || room.ID == uuid.Nil || actor == uuid.Nil {
		return chat.ErrNotParticipant
	}
	switch room.Type {
	case chat.ChatTypeGroup, chat.ChatTypeChannel:
		return nil
	case chat.ChatTypePrivate:
		var peers []uuid.UUID
		if err := tx.Model(&chat.ChatParticipant{}).
			Where("chat_id = ? AND user_id <> ? AND left_at IS NULL", room.ID, actor).
			Order("user_id").Limit(2).Pluck("user_id", &peers).Error; err != nil {
			return err
		}
		if len(peers) != 1 {
			return chat.ErrPermissionDenied
		}
		return authorizePrivateChatPair(tx, actor, peers[0])
	default:
		return chat.ErrPermissionDenied
	}
}

func loadDeliveryScope(tx *gorm.DB, actor *models.User, chatID uuid.UUID) (*chat.Chat, *chat.ChatParticipant, error) {
	room, participant, err := loadChatMutationScope(tx, actor, chatID)
	if err != nil {
		return nil, nil, err
	}
	if err := authorizeRoomDelivery(tx, room, actor.ID); err != nil {
		return nil, nil, err
	}
	return room, participant, nil
}

// The scheduler already owns a message row lock. Do not take a second
// FOR UPDATE lock on the room in the opposite order to regular mutations.
func authorizeActiveDelivery(tx *gorm.DB, chatID, authorID uuid.UUID) error {
	var room chat.Chat
	if err := tx.Model(&chat.Chat{}).Select("chats.id", "chats.type").
		Joins("JOIN chat_participants AS sender ON sender.chat_id = chats.id AND sender.user_id = ? AND sender.left_at IS NULL", authorID).
		Where("chats.id = ?", chatID).Take(&room).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return chat.ErrNotParticipant
		}
		return err
	}
	return authorizeRoomDelivery(tx, &room, authorID)
}
