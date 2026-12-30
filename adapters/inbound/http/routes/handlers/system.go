package handlers

import (
	"core/adapters/inbound/http/middleware"
	"core/application/ports"
	usecases "core/application/usecases"
	"core/constants"
	"core/models"
	"core/utils"
	"encoding/json"
	"errors"
	"log"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

// TranslationMap map[string]Translation

// CountryResponse tek ülke objesi
type CountryResponse struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type OrientationData struct {
	ID           string            `json:"id"`
	Key          string            `json:"key"`
	Translations map[string]string `json:"translations"`
}

type GroupedAttributes struct {
	Category   string          `json:"category"`
	Attributes json.RawMessage `json:"attributes"` // JSON array olarak döner
}

type SystemHandler struct {
	service *usecases.NotificationsService
}

func NewSystemHandler(service *usecases.NotificationsService) *SystemHandler {
	return &SystemHandler{service: service}
}

func HandleInitialSync(service *usecases.SystemService) fiber.Handler {
	return func(c fiber.Ctx) error {
		initialData, err := service.InitialSync(c.Context())
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrPreferencesFetchFailed)
		}

		return utils.SendSuccess(c, fiber.StatusOK, initialData)
	}
}

func HandleVapidGetKey(service *usecases.SystemService) fiber.Handler {
	return func(c fiber.Ctx) error {
		key, err := service.VapidPublicKey(c.Context())
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrVapidKeyGenerationFailed)
		}

		resp := struct {
			PublicKey string `json:"key"`
		}{
			PublicKey: key,
		}

		return utils.SendSuccess(c, fiber.StatusOK, resp)
	}
}

func HandleVapidSubscribe(service *usecases.SystemService) fiber.Handler {
	return func(c fiber.Ctx) error {
		authUser, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		// Multipart formu oku (dosyalar ve alanlar)
		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}

		// subscription JSON stringini al
		subscriptionJsonArr := form.Value["subscriptions"]
		if len(subscriptionJsonArr) != 1 || subscriptionJsonArr[0] == "" || len(subscriptionJsonArr[0]) > 8192 {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}
		subscriptionJson := subscriptionJsonArr[0]

		var newSub models.Subscription
		if err := json.Unmarshal([]byte(subscriptionJson), &newSub); err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}

		// Never trust a session identifier supplied in browser JSON.
		newSub.SessionKey = middleware.GetSession(c).Key()
		if newSub.SessionKey == "" {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}
		if !usecases.ValidPushSubscription(newSub) {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}
		if err := service.SaveVapidSubscription(c.Context(), authUser.ID, newSub); err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrVapidSubscriptionFailed)
		}

		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{
			"message": "Subscription saved",
		})
	}
}

func HandleGetNotifications(s *usecases.NotificationsService) fiber.Handler {
	return func(c fiber.Ctx) error {
		authUser, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		// Multipart form parse etmeye gerek yoksa atla.
		// Eğer parse etmek istersen:
		// form, err := c.MultipartForm()
		// if err != nil { ... }

		notifications, err := s.FetchNotifications(c.Context(), authUser.ID, 1)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrNotificationsFetchFailed)
		}

		inbox := make([]usecases.NotificationView, 0, len(notifications))
		for _, item := range notifications {
			inbox = append(inbox, usecases.InboxNotification(&item, authUser.PublicID))
		}
		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{
			"notifications": inbox,
		})
	}
}

func HandleFetchPaymentMethods(service *usecases.SystemService) fiber.Handler {
	return func(c fiber.Ctx) error {
		pm, err := service.PaymentMethod(c.Context())
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return utils.SendErrorWithMessage(c, fiber.StatusNotFound, constants.ErrPaymentMethodNotFound, "Payment method not found")
			}

			log.Printf("db error fetching payment method: %v", err)
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrPaymentMethodFetchFailed, "Payment method fetch failed")
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, pm, "Payment method fetched successfully")
	}
}

// HandleMarkNotificationsSeen accepts exactly one UUID or an explicit all=true.
// The owner is always taken from the authenticated session.
func HandleMarkNotificationsSeen(s *usecases.NotificationsService) fiber.Handler {
	return func(c fiber.Ctx) error {
		actor, ok := middleware.GetAuthenticatedUser(c)
		if !ok || actor == nil || actor.ID == uuid.Nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}
		rawID, rawAll := requestField(c, "notification_id"), requestField(c, "all")
		all := rawAll == "true"
		var id uuid.UUID
		var err error
		if !all {
			id, err = uuid.Parse(rawID)
		}
		if err != nil || (all && rawID != "") || (!all && (id == uuid.Nil || (rawAll != "" && rawAll != "false"))) {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		updated, err := s.MarkRead(c.Context(), actor.ID, id, all)
		if errors.Is(err, ports.ErrNotFound) {
			return utils.SendError(c, fiber.StatusNotFound, constants.ErrNotFound)
		}
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}
		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{"is_read": true, "updated": updated})
	}
}
