package repositories

import (
	"core/application/types"
	"core/constants"
	domainuser "core/domain/user"
	"core/models"
	"core/models/post"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

func postViewer(filters types.Filter) uuid.UUID {
	return postActorID(filters.AuthUser)
}

func postActorID(actor *types.Actor) uuid.UUID {
	if actor == nil {
		return uuid.Nil
	}
	return actor.ID
}

// A post can narrow the profile's audience, never widen it. Keep the creation
// limit on the post too, so opening a profile doesn't publish older private posts.
func storedPostAudience(profile constants.PrivacyLevel, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "private" {
		return requested, nil
	}
	if !domainuser.PrivacyLevel(profile).IsValid() {
		return "private", nil
	}
	if requested == "" || requested == "public" || requested == "community" {
		if profile != constants.PrivacyPublic {
			return string(profile), nil
		}
		if requested == "community" {
			return requested, nil
		}
		return "public", nil
	}
	if !domainuser.PrivacyLevel(requested).IsValid() {
		return "", constants.ErrInvalidInput
	}
	// Reject conflicting stale choices instead of silently changing the recipients.
	if profile != constants.PrivacyPublic && requested != string(profile) {
		return "", constants.ErrInvalidInput
	}
	return requested, nil
}

// The author and the saved audience are independent checks. Apply both in
// the query, before pagination, even for old posts marked public.
func postVisibility(viewer uuid.UUID, alias string) func(*gorm.DB) *gorm.DB {
	return func(q *gorm.DB) *gorm.DB {
		authors := repositorySubquery(q).Model(&models.User{}).Select("users.id").
			Where("users.user_role NOT IN ?", []constants.UserRole{constants.UserRoleBanned, constants.UserRoleDeleted, constants.UserRolePending})
		audience := "COALESCE(NULLIF(" + alias + ".audience, ''), 'public')"
		author := alias + ".author_id"
		if viewer == uuid.Nil {
			return q.Where(author+" IN (?)", authors.Where("users.privacy_level = ?", constants.PrivacyPublic)).
				Where(audience + " = 'public'")
		}
		authors = userAudienceScope(userBlockScope(authors, viewer, "users"), viewer, "users")
		members := repositorySubquery(q).Model(&models.User{}).Select("id").
			Where("domain = (?)", userDomainSubquery(q, viewer))
		allowed := relationshipAudience(q, viewer, author, audience).
			Or(repositorySubquery(q).Where(alias+".audience = ?", "community").Where(author+" IN (?)", members))
		return q.Where(author+" IN (?)", authors).Where(allowed)
	}
}

func visiblePosts(db *gorm.DB, viewer uuid.UUID) *gorm.DB {
	return db.Model(&post.Post{}).Where("posts.published = TRUE").
		Where("posts.post_kind NOT IN ?", []post.PostKind{post.PostKindChat, post.PostKindMessage}).
		Scopes(postVisibility(viewer, "posts"))
}
