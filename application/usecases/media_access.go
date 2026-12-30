package usecases

import (
	"context"
	"core/application/ports"
	domainmedia "core/domain/media"
	"errors"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

type MediaAccessDecision struct {
	Allowed bool
	Public  bool
	NoStore bool
}

type MediaAccessService struct {
	repository             ports.MediaAccessRepository
	privatePhotoAuthorizer ports.PrivatePhotoAccessAuthorizer
}

func NewMediaAccessService(repository ports.MediaAccessRepository, authorizers ...ports.PrivatePhotoAccessAuthorizer) *MediaAccessService {
	service := &MediaAccessService{repository: repository}
	if len(authorizers) > 0 {
		service.privatePhotoAuthorizer = authorizers[0]
	} else if authorizer, ok := repository.(ports.PrivatePhotoAccessAuthorizer); ok {
		service.privatePhotoAuthorizer = authorizer
	}
	return service
}

func (s *MediaAccessService) Authorize(ctx context.Context, storagePrefix string, userPublicID *int64, requestedPaths ...string) (MediaAccessDecision, error) {
	access, err := s.repository.FindMediaFileAccess(ctx, storagePrefix)
	if err != nil {
		return MediaAccessDecision{}, err
	}

	policy := domainmedia.FileAccessPolicy{
		MediaPublic:    access.IsPublic,
		AttachedToPost: access.PostID != nil,
		PostPublished:  access.Published,
		Audience:       stringValue(access.Audience),
		ChatMedia:      mediaAccessIsChat(access),
	}
	// Even legacy public attachments follow the author's current privacy and
	// block list. The same URL can become private between two requests.
	profilePhoto := mediaAccessIsProfilePhoto(access)
	if (policy.AttachedToPost && !policy.ChatMedia) || profilePhoto {
		viewer := uuid.Nil
		if userPublicID != nil {
			principal, err := s.repository.FindMediaAccessPrincipal(ctx, *userPublicID)
			if errors.Is(err, ports.ErrNotFound) {
				return MediaAccessDecision{}, nil
			}
			if err != nil {
				return MediaAccessDecision{}, err
			}
			if isMediaModerator(principal.Role) || mediaAccessOwnedBy(access, principal.ID) {
				return MediaAccessDecision{Allowed: true, NoStore: true}, nil
			}
			viewer = principal.ID
		}
		if profilePhoto && access.IsPublic {
			allowed, err := s.repository.CanViewUserProfile(ctx, access.OwnerID, viewer)
			if err != nil {
				return MediaAccessDecision{}, err
			}
			return MediaAccessDecision{Allowed: allowed, Public: allowed && viewer == uuid.Nil, NoStore: true}, nil
		}
		if !access.IsPublic || !access.Published || access.PostID == nil {
			return MediaAccessDecision{}, nil
		}
		allowed, err := s.repository.CanViewPostMedia(ctx, *access.PostID, viewer)
		if err != nil {
			return MediaAccessDecision{}, err
		}
		return MediaAccessDecision{Allowed: allowed, Public: allowed && viewer == uuid.Nil, NoStore: true}, nil
	}
	if access.OwnerType == "post" && !policy.AttachedToPost {
		return MediaAccessDecision{}, nil
	}
	if policy.PubliclyAccessible() {
		return MediaAccessDecision{Allowed: true, Public: true}, nil
	}
	if access.OwnerType == "chat" {
		if repository, ok := s.repository.(ports.PublicGroupAvatarAccess); ok {
			public, err := repository.IsPublicGroupAvatar(ctx, storagePrefix)
			if err != nil {
				return MediaAccessDecision{}, err
			}
			if public {
				return MediaAccessDecision{Allowed: true, Public: true, NoStore: true}, nil
			}
		}
	}
	if userPublicID == nil {
		return MediaAccessDecision{}, nil
	}

	principal, err := s.repository.FindMediaAccessPrincipal(ctx, *userPublicID)
	if errors.Is(err, ports.ErrNotFound) {
		return MediaAccessDecision{}, nil
	}
	if err != nil {
		return MediaAccessDecision{}, err
	}
	policy.PrivilegedViewer = isMediaModerator(principal.Role)
	policy.OwnerViewer = mediaAccessOwnedBy(access, principal.ID)
	if mediaAccessIsPrivatePhoto(access) && !policy.PrivilegedViewer && !policy.OwnerViewer {
		// Album grants intentionally cover only re-encoded variants. The raw
		// upload may retain EXIF/GPS metadata and must remain owner-only even
		// when a viewer can infer its filename from a variant URL.
		if len(requestedPaths) == 0 || !privatePhotoProcessedVariant(requestedPaths[0]) || s.privatePhotoAuthorizer == nil {
			return MediaAccessDecision{}, nil
		}
		visible, err := s.repository.CanViewUserProfile(ctx, access.OwnerID, principal.ID)
		if err != nil || !visible {
			return MediaAccessDecision{}, err
		}
		policy.PrivatePhotoGrant, err = s.privatePhotoAuthorizer.HasApprovedPrivatePhotoAccess(ctx, access.OwnerID, principal.ID)
		if err != nil {
			return MediaAccessDecision{}, err
		}
	}
	if policy.ChatMedia && access.ChatID != nil {
		if repository, ok := s.repository.(ports.SharedChatMediaAccess); ok && access.OwnerType == "post" {
			// A file can be attached to several chats. Authorize a visible message
			// association, independent of whichever attachment the lookup returned.
			policy.ChatParticipant, err = repository.HasVisibleChatFileAccess(ctx, storagePrefix, principal.ID)
		} else {
			policy.ChatParticipant, err = s.repository.IsActiveChatParticipant(ctx, *access.ChatID, principal.ID)
		}
		if err != nil {
			return MediaAccessDecision{}, err
		}
	}

	return MediaAccessDecision{Allowed: policy.Accessible()}, nil
}

func mediaAccessIsProfilePhoto(access ports.MediaFileAccess) bool {
	return strings.EqualFold(strings.TrimSpace(access.Role), "profile") &&
		strings.EqualFold(strings.TrimSpace(access.OwnerType), "user")
}

func privatePhotoProcessedVariant(requestedPath string) bool {
	extension := strings.ToLower(filepath.Ext(requestedPath))
	if extension != ".webp" {
		return false
	}
	stem := strings.TrimSuffix(filepath.Base(requestedPath), extension)
	for _, aspect := range []string{"square", "landscape", "portrait"} {
		for _, size := range []string{"icon", "thumb", "sm", "md", "lg"} {
			if strings.HasSuffix(stem, "_"+aspect+"_"+size) {
				return true
			}
		}
	}
	return false
}

func mediaAccessIsPrivatePhoto(access ports.MediaFileAccess) bool {
	return strings.EqualFold(strings.TrimSpace(access.Role), "private_photo") &&
		strings.EqualFold(strings.TrimSpace(access.OwnerType), "user")
}

func mediaAccessIsChat(access ports.MediaFileAccess) bool {
	switch strings.ToLower(strings.TrimSpace(access.Role)) {
	case "chat_image", "chat_media", "chat_video":
		return true
	}
	switch strings.ToLower(strings.TrimSpace(access.PostKind)) {
	case "chat", "message":
		return true
	}
	return strings.EqualFold(strings.TrimSpace(access.ContentableType), "chat")
}

func mediaAccessOwnedBy(access ports.MediaFileAccess, principalID uuid.UUID) bool {
	if mediaAccessIsChat(access) {
		return false
	}
	if access.PostAuthorID != nil {
		return *access.PostAuthorID == principalID
	}
	return access.PostID == nil && strings.EqualFold(access.OwnerType, "user") && access.OwnerID == principalID
}

func isMediaModerator(role string) bool {
	switch strings.ToLower(strings.TrimSpace(role)) {
	case "moderator", "admin", "super_admin":
		return true
	default:
		return false
	}
}

func stringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
