package handlers

import (
	usecases "core/application/usecases"
	"core/constants"
	"core/utils"
	"errors"

	"github.com/gofiber/fiber/v3"
)

func HandleGatewayEvent(s *usecases.GatewayEventService) fiber.Handler {
	return func(c fiber.Ctx) error {
		body := c.BodyRaw()
		if len(body) > 256<<10 {
			return utils.SendError(c, fiber.StatusRequestEntityTooLarge, constants.ErrInvalidInput)
		}
		if err := s.Receive(c.Context(), body, c.Get("X-Gateway-Timestamp"), c.Get("X-Gateway-Signature")); err != nil {
			if errors.Is(err, constants.ErrInvalidInput) {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
			// The gateway retries every status outside 2xx.
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrBillingUnavailable)
		}
		return c.SendStatus(fiber.StatusOK)
	}
}
