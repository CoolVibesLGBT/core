package handlers

import (
	"core/adapters/inbound/http/middleware"
	upload "core/adapters/media"
	"core/application/usecases"
	"core/constants"
	"core/models/post"
	"core/utils"
	"errors"
	"strconv"
	"unicode/utf8"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func HandleUserCheckIn(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok || user == nil || user.ID == uuid.Nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}
		item, err := s.CheckIn(c.Context(), form.Value, upload.FromMultipartFiles(form.File["images[]"], form.File["videos[]"]), user, post.PostKindCheckIn)
		if errors.Is(err, constants.ErrPostLocationCoordinates) || errors.Is(err, constants.ErrInvalidInput) || isPollCreationValidationError(err) {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrFailedtoCheckIn)
		}
		return utils.SendSuccess(c, fiber.StatusCreated, item)
	}
}

func HandleFetchCheckIns(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok || user == nil || user.ID == uuid.Nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		filters, err := ParseFilters(c, user)
		if err != nil || (filters.Search != nil && utf8.RuneCountInString(*filters.Search) > 120) ||
			(getParam(c, "cursor") != "" && (filters.Cursor == nil || *filters.Cursor <= 0)) {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		filters.PostKind = post.PostKindCheckIn
		// Distance is used as a sort cursor by other endpoints. The spatial
		// radius here is independent of the newest-first public ID cursor.
		if raw := getParam(c, "radius_m"); raw != "" {
			radius, err := strconv.Atoi(raw)
			if err != nil || radius < 1 || radius > 100000 || filters.Latitude == nil {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
			filters.RadiusMeters = radius
		} else if filters.Latitude != nil {
			filters.RadiusMeters = 25000
		}
		posts, err := s.FetchCheckIns(filters)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		return utils.SendSuccess(c, fiber.StatusOK, posts)
	}
}
