package handlers

import (
	"core/adapters/inbound/http/middleware"
	usecases "core/application/usecases"
	"core/constants"
	"core/utils"
	"errors"
	"strconv"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type PaymentHandler struct {
	service *usecases.PaymentService
}

func NewPaymentHandler(service *usecases.PaymentService) *PaymentHandler {
	return &PaymentHandler{service: service}
}

func HandleStripeThin(s *usecases.PaymentService) fiber.Handler {
	return stripeWebhook(s, true)
}

func HandleStripeSnapshot(s *usecases.PaymentService) fiber.Handler {
	return stripeWebhook(s, false)
}

func stripeWebhook(s *usecases.PaymentService, thin bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		body := c.BodyRaw()
		if len(body) > 256<<10 {
			return utils.SendError(c, fiber.StatusRequestEntityTooLarge, constants.ErrInvalidInput)
		}
		if err := s.StripeWebhook(c.Context(), thin, body, c.Get("Stripe-Signature")); err != nil {
			if errors.Is(err, constants.ErrInvalidInput) {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
			// Include transient storage and optimistic write conflicts in retries.
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrBillingUnavailable)
		}
		return c.SendStatus(fiber.StatusOK)
	}
}

func HandlePremiumStatus(service *usecases.PaymentService) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok || user == nil || user.ID == uuid.Nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		status, err := service.PremiumStatus(c.Context(), user.ID)
		if err != nil {
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrBillingUnavailable)
		}
		return utils.SendSuccess(c, fiber.StatusOK, status)
	}
}

func HandlePremiumLink(service *usecases.PaymentService) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok || user == nil || user.ID == uuid.Nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		if c.Method() != fiber.MethodPost {
			return c.SendStatus(fiber.StatusMethodNotAllowed)
		}
		link, err := service.PremiumLink(c.Context(), user.ID, c.FormValue("plan"))
		switch {
		case errors.Is(err, constants.ErrInvalidInput):
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		case errors.Is(err, constants.ErrBillingConflict):
			return utils.SendError(c, fiber.StatusConflict, constants.ErrBillingConflict)
		case err != nil:
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrBillingUnavailable)
		}
		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{"url": link})
	}
}

func HandleWalletTransactions(service *usecases.PaymentService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok || user == nil || user.ID == uuid.Nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		limit := constants.DEFAULT_LIMIT
		if raw := requestField(c, "limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n <= 0 || n > constants.MAXIMUM_LIMIT {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
			limit = n
		}
		cursor, err := parseMatchListCursor(requestField(c, "cursor"))
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		page, err := service.Transactions(c.Context(), user.ID, cursor, limit)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}
		_, next, err := encodeSocialCursorPair(cursor, page.Next)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{
			"balance": page.Balance.String(), "transactions": page.Entries,
			"cursor": fiber.Map{"next": next},
		})
	}
}
