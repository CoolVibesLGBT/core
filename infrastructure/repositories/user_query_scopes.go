package repositories

import (
	"core/constants"
	domainuser "core/domain/user"
	"core/models"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"time"
)

func repositorySubquery(db *gorm.DB) *gorm.DB { return db.Session(&gorm.Session{NewDB: true}) }
func userDomainSubquery(db *gorm.DB, viewer uuid.UUID) *gorm.DB {
	return repositorySubquery(db).Model(&models.User{}).Select("domain").Where("id = ?", viewer)
}
func userEngagementIDs(db *gorm.DB) *gorm.DB {
	return repositorySubquery(db).Model(&models.Engagement{}).Select("id").Where("contentable_type = ?", models.EngagementContentableTypeUser)
}
func userRelationshipTargets(db *gorm.DB, viewer uuid.UUID, kind models.EngagementKind, reverse bool) *gorm.DB {
	query := repositorySubquery(db).Model(&models.EngagementDetail{}).Where("engagement_id IN (?)", userEngagementIDs(db)).Where("kind = ?", kind)
	if reverse {
		return query.Select("engager_id").Where("engagee_id = ?", viewer)
	}
	return query.Select("engagee_id").Where("engagee_id IS NOT NULL").Where("engager_id = ?", viewer)
}
func userBlockScope(query *gorm.DB, viewer uuid.UUID, alias string) *gorm.DB {
	return query.Where(alias+".id NOT IN (?)", userRelationshipTargets(query, viewer, models.EngagementKindBlocking, false)).
		Where(alias+".id NOT IN (?)", userRelationshipTargets(query, viewer, models.EngagementKindBlocking, true))
}
func userAudienceScope(query *gorm.DB, viewer uuid.UUID, alias string) *gorm.DB {
	return query.Where(relationshipAudience(query, viewer, alias+".id", alias+".privacy_level"))
}

func relationshipAudience(query *gorm.DB, viewer uuid.UUID, id, level string) *gorm.DB {
	fresh := func() *gorm.DB { return repositorySubquery(query) }
	friendIDs := fresh().Model(&models.EngagementDetail{}).
		Select("CASE WHEN engager_id = ? THEN engagee_id ELSE engager_id END", viewer).
		Where("kind = ? AND details->>'status' = ?", models.EngagementKindFriendship, string(domainuser.FriendshipAccepted)).
		Where("engager_id = ? OR engagee_id = ?", viewer, viewer)
	friends := fresh().Where(level+" = ?", constants.PrivacyFriendsOnly).Where(id+" IN (?)", friendIDs)
	following := userRelationshipTargets(query, viewer, models.EngagementKindFollowing, false)
	followers := userRelationshipTargets(query, viewer, models.EngagementKindFollowing, true)
	followsOnly := fresh().Where(level+" = ?", constants.PrivacyFollowersOnly).Where(id+" IN (?)", following)
	mutuals := fresh().Where(level+" = ?", constants.PrivacyMutualsOnly).Where(id+" IN (?)", following).Where(id+" IN (?)", followers)
	allowed := fresh().Where(id+" = ?", viewer).Or(level+" = ?", constants.PrivacyPublic).Or(friends).Or(followsOnly).Or(mutuals)
	return allowed
}

func localLiveSessionScope(query *gorm.DB, alias string) *gorm.DB {
	owners := repositorySubquery(query).Model(&models.BroadcastSession{}).Select("owner_id").Where("ended_at IS NULL AND expires_at > ?", time.Now().UTC())
	allowed := repositorySubquery(query).Where(alias+".is_bot = ?", true).Or(alias+".id IN (?)", owners)
	return query.Where(allowed)
}
