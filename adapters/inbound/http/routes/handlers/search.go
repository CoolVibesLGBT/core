package handlers

import (
	"core/adapters/inbound/http/middleware"
	"core/application/ports"
	"core/application/types"
	"core/application/usecases"
	"core/constants"
	"core/models/post"
	"core/utils"
	"strings"

	"github.com/gofiber/fiber/v3"
)

const (
	searchScopeAll      = "all"
	searchScopePeople   = "people"
	searchScopeEvents   = "events"
	searchScopePosts    = "posts"
	searchScopePlaces   = "places"
	searchScopeLocation = "locations"
)

// HandleGlobalSearch serves the web search screen with one stable response.
// The underlying repositories remain responsible for their own result shape,
// while this handler keeps the public API grouped by the UI filters.
func HandleGlobalSearch(userService *usecases.UserService, postService *usecases.PostService, groupServices ...ports.ChatGroupList) fiber.Handler {
	return func(c fiber.Ctx) error {
		query := strings.TrimSpace(getParam(c, "query"))
		if query == "" {
			query = strings.TrimSpace(getParam(c, "search"))
		}
		if query == "" {
			query = strings.TrimSpace(getParam(c, "q"))
		}
		if n := len([]rune(query)); n < 2 || n > 120 {
			return utils.SendErrorWithMessage(
				c,
				fiber.StatusBadRequest,
				constants.ErrInvalidInput,
				"query must contain between 2 and 120 characters",
			)
		}

		c.Set(fiber.HeaderCacheControl, "private, no-store")
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		if filters.Limit <= 0 {
			filters.Limit = constants.DEFAULT_LIMIT
		}
		// A global request can fan out to four collections. Keep one request
		// bounded even if a caller sends the maximum generic API limit.
		if filters.Limit > constants.DEFAULT_LIMIT {
			filters.Limit = constants.DEFAULT_LIMIT
		}
		filters.Search = &query

		scope := strings.ToLower(strings.TrimSpace(getParam(c, "scope")))
		if scope == "" {
			scope = strings.ToLower(strings.TrimSpace(getParam(c, "type")))
		}
		if scope == "" {
			scope = searchScopeAll
		}
		if scope == searchScopeLocation {
			scope = searchScopePlaces
		}
		if scope != searchScopeAll && scope != searchScopePeople && scope != searchScopeEvents && scope != searchScopePosts && scope != searchScopePlaces && scope != "groups" {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "invalid search scope")
		}

		result := types.GlobalSearchResult{
			Query:  query,
			Groups: []types.ChatGroupPreview{},
			Users:  []types.PublicUserSummary{},
			Events: []types.PublicPost{},
			Posts:  []types.PublicPost{},
			Places: []types.PublicPost{},
		}

		if (scope == searchScopeAll || scope == "groups") && len(groupServices) > 0 && groupServices[0] != nil {
			groups, _, searchErr := groupServices[0].ListPublicGroups(c.Context(), ports.PublicGroupQuery{Search: query, Limit: filters.Limit})
			if searchErr != nil {
				return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
			}
			result.Groups = groups
		}

		if scope == searchScopeAll || scope == searchScopePeople {
			users, searchErr := userService.SearchPublicUsers(filters)
			if searchErr != nil {
				return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrDatabaseError, "failed to search users: "+searchErr.Error())
			}
			result.Users = users
		}

		if scope == searchScopeAll || scope == searchScopePosts {
			postFilters := filters
			postFilters.PostKind = ""
			posts, searchErr := postService.SearchPost(postFilters)
			if searchErr != nil {
				return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrDatabaseError, "failed to search posts: "+searchErr.Error())
			}
			result.Posts = posts.Posts
		}

		if scope == searchScopeAll || scope == searchScopeEvents {
			eventFilters := filters
			eventFilters.PostKind = post.PostKindEvent
			events, searchErr := postService.SearchPost(eventFilters)
			if searchErr != nil {
				return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrDatabaseError, "failed to search events: "+searchErr.Error())
			}
			result.Events = events.Posts
		}

		if scope == searchScopeAll || scope == searchScopePlaces {
			placeFilters := filters
			placeFilters.PostKind = post.PostKindPlace
			places, searchErr := postService.SearchPost(placeFilters)
			if searchErr != nil {
				return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrDatabaseError, "failed to search places: "+searchErr.Error())
			}
			result.Places = append(result.Places, places.Posts...)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, result, "Search results fetched successfully")
	}
}
