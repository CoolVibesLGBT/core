package repositories

import (
	"core/application/types"
	"core/models"
	"core/models/utils"
	"strings"

	"github.com/google/uuid"
	"gorm.io/gorm"
)

// Apply privacy, search and distance before the cursor limit so that a page
// containing filtered authors cannot hide valid check-ins on later pages.
func checkInScope(query *gorm.DB, filters types.Filter) *gorm.DB {
	if filters.AuthUser == nil || filters.AuthUser.ID == uuid.Nil {
		return query.Where("FALSE")
	}
	viewer := filters.AuthUser.ID
	authors := repositorySubquery(query).Model(&models.User{}).Select("users.id")
	authors = userAudienceScope(userBlockScope(authors, viewer, "users"), viewer, "users")
	query = query.Where("posts.author_id IN (?)", authors)
	// A shared post location is distinct from an author's current location.
	locations := repositorySubquery(query).Model(&utils.Location{}).Select("locations.contentable_id").
		Where("locations.contentable_type = ?", utils.LocationOwnerPost)
	if filters.RadiusMeters > 0 {
		if filters.Latitude == nil || filters.Longitude == nil {
			return query.Where("FALSE")
		}
		locations = locations.Where("locations.location_point IS NOT NULL").
			Where("ST_DWithin(locations.location_point, "+nearbyPointSQL+", ?)", *filters.Longitude, *filters.Latitude, filters.RadiusMeters)
	}
	if filters.Search != nil && strings.TrimSpace(*filters.Search) != "" {
		// Match user text literally rather than letting '%' and '_' become wildcards.
		match := "%" + strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(strings.TrimSpace(*filters.Search)) + "%"
		text := repositorySubquery(query).Where("posts.content::text ILIKE ? ESCAPE '!'", match).
			Or("posts.title::text ILIKE ? ESCAPE '!'", match).
			Or("posts.extras->>'tags' ILIKE ? ESCAPE '!'", match)
		place := repositorySubquery(query).Where("locations.address ILIKE ? ESCAPE '!'", match).
			Or("locations.city ILIKE ? ESCAPE '!'", match).
			Or("locations.display ILIKE ? ESCAPE '!'", match)
		if filters.RadiusMeters > 0 {
			// Correlate the text branch with the spatial result. An author or content
			// match must never bypass the requested radius.
			query = query.Where("posts.id IN (?)", locations)
		}
		return query.Where(text.Or("posts.id IN (?)", locations.Session(&gorm.Session{}).Where(place)))
	}
	if filters.RadiusMeters > 0 {
		query = query.Where("posts.id IN (?)", locations)
	}
	return query
}
