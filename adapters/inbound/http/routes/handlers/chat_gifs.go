package handlers

import (
	"core/adapters/inbound/http/middleware"
	"core/constants"
	"core/models/chat"
	"core/utils"

	"github.com/gofiber/fiber/v3"
)

func HandleGIFSearch(c fiber.Ctx) error {
	if _, ok := middleware.GetAuthenticatedUser(c); !ok {
		return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
	}
	page, err := chat.SearchGIFs(requestField(c, "query"), requestField(c, "offset"))
	if err != nil {
		return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
	}
	return utils.SendSuccess(c, fiber.StatusOK, page)
}
