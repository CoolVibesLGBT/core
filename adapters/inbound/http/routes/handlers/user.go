package handlers

import (
	"context"
	"core/adapters/inbound/http/middleware"
	upload "core/adapters/media"
	"core/application/ports"
	"core/application/types"
	usecases "core/application/usecases"
	"core/constants"
	domainuser "core/domain/user"
	"core/models"
	"core/utils"
	"errors"
	"strconv"
	"strings"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func HandleUserReport(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		authUser, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		userID, err := strconv.ParseInt(requestField(c, "user_id"), 10, 64)
		if err != nil || userID <= 0 {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, usecases.ErrUserIDRequired.Error())
		}
		kind, description := reportFields(c)
		if kind == "" {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, ports.ErrInvalidReportKind.Error())
		}
		if err := validateReportFields(kind, description); err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		err = s.Report(c.Context(), userID, kind, description, authUser)
		switch {
		case err == nil:
			return utils.SendSuccessWithMessage(c, fiber.StatusOK, nil, "User reported successfully")
		case errors.Is(err, usecases.ErrCannotReportSelf), errors.Is(err, usecases.ErrUserIDRequired), errors.Is(err, ports.ErrInvalidReportKind):
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		case errors.Is(err, ports.ErrReportTargetNotFound):
			return utils.SendError(c, fiber.StatusNotFound, constants.ErrUserNotFound)
		default:
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
		}
	}
}

type UserHandler struct {
	service *usecases.UserService
}

func NewUserHandler(service *usecases.UserService) *UserHandler {
	return &UserHandler{service: service}
}

func HandleRegister(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}

		userObj, token, err := s.RegisterUser(c.Context(), usecases.RegisterInput{
			AdultConsent:   len(form.Value["adult_consent"]) == 1 && multipartValue(form.Value, "adult_consent") == "true",
			Name:           multipartValue(form.Value, "name"),
			Nickname:       multipartValue(form.Value, "nickname"),
			Password:       multipartValue(form.Value, "password"),
			Domain:         multipartValue(form.Value, "domain"),
			Email:          multipartValue(form.Value, "email"),
			Captcha:        multipartValue(form.Value, "captcha"),
			RecaptchaToken: multipartValue(form.Value, "recaptchaToken"),
			Referral:       multipartValue(form.Value, "referralCode"),
		})
		if err != nil {
			if errors.Is(err, constants.ErrInvalidCaptcha) {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidCaptcha)
			}
			if errors.Is(err, usecases.ErrCaptchaUnavailable) || errors.Is(err, usecases.ErrCaptchaNotConfigured) {
				return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrCaptchaUnavailable)
			}
			if errors.Is(err, domainuser.ErrInvalidReferralCode) || errors.Is(err, domainuser.ErrReferralUnavailable) {
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
			}
			if errors.Is(err, ports.ErrRegistrationPersistence) {
				return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
			}
			switch {
			case errors.Is(err, usecases.ErrUsernameAlreadyExists), errors.Is(err, usecases.ErrEmailAlreadyExists):
				return utils.SendError(c, fiber.StatusConflict, constants.ErrUserExists)
			case isProfileValidationError(err), errors.Is(err, domainuser.ErrInvalidDomain), errors.Is(err, domainuser.ErrUsernameRequired), errors.Is(err, domainuser.ErrUsernameInvalidFormat), errors.Is(err, domainuser.ErrDisplayNameRequired), errors.Is(err, domainuser.ErrAdultConsentRequired):
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
			default:
				return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
			}
		}

		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{
			"user":  usecases.AuthUserResponse(userObj),
			"token": token,
		})
	}
}

func HandleLogin(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		userObj, token, err := s.LoginUser(c.Context(), usecases.LoginInput{
			UserName: multipartValue(form.Value, "nickname"),
			Password: multipartValue(form.Value, "password"),
		})
		if err != nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrInvalidInput)
		}

		payload := fiber.Map{
			"user":  usecases.AuthUserResponse(userObj),
			"token": token,
		}
		return utils.SendSuccess(c, fiber.StatusOK, payload)
	}
}

func multipartValue(values map[string][]string, key string) string {
	items := values[key]
	if len(items) == 0 {
		return ""
	}
	return items[0]
}

func HandleAuthCheck(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		sessionUser, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		// Authentication middleware deliberately stores a lightweight session
		// projection. Reload the account internally, then cross the HTTP boundary
		// through the allowlisted public-ID projection.
		user, err := s.GetUserByID(sessionUser.ID)
		if errors.Is(err, ports.ErrNotFound) || (err == nil && user == nil) {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}
		if err != nil {
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrDatabaseError)
		}
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		return utils.SendSuccess(c, fiber.StatusOK, usecases.AuthUserResponse(user))
	}
}

func HandleFetchUserProfile(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		username := c.FormValue("nickname")
		if username == "" {
			username = c.FormValue("username")
		}

		if username == "" {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrUsernameRequired)
		}
		viewer, _ := middleware.GetAuthenticatedUser(c)
		userObj, err := s.FetchUserProfileForViewer(c.Context(), username, viewer)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrUserNotFound)
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"user": userObj,
		}, "User fetched successfully")
	}
}

func HandleUploadAvatar(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		fileHeader, err := c.FormFile("avatar")
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		newAvatar, err := s.UpdateAvatar(c.Context(), upload.FromMultipart(fileHeader), user)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrMediaUploadFailed)
		}

		user.AvatarID = &newAvatar.ID
		user.Avatar = newAvatar

		updatedUser, err := s.GetUserByID(user.ID)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrMediaUploadFailed)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"user": usecases.AuthUserResponse(updatedUser),
		}, "Avatar updated successfully")
	}
}

func HandleUploadCover(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		// Dosyayı al
		fileHeader, err := c.FormFile("cover")
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		// UpdateCover fonksiyonunu çağır
		newCover, err := s.UpdateCover(c.Context(), upload.FromMultipart(fileHeader), user)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrMediaUploadFailed)
		}

		// user içindeki avatar yerine cover alanlarını güncelle
		user.CoverID = &newCover.ID
		user.Cover = newCover

		updatedUser, err := s.GetUserByID(user.ID)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrMediaUploadFailed)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"user": usecases.AuthUserResponse(updatedUser),
		}, "Cover updated successfully")
	}
}

func HandleUploadStory(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrMediaInvalidFile)
		}
		storyFiles := append(form.File["story"], form.File["story[]"]...)
		images := form.File["images[]"]
		videos := form.File["videos[]"]
		if len(storyFiles)+len(images)+len(videos) == 0 {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrMediaInvalidFile)
		}

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		newStory, err := s.AddStory(c.Context(), form.Value, upload.FromMultipartFiles(storyFiles, images, videos), user)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrMediaUploadFailed)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"story": newStory,
		}, "Story added successfully")
	}
}

func HandleLogout(service *usecases.SessionService) fiber.Handler {
	return func(c fiber.Ctx) error {
		session := middleware.GetSession(c)
		if session == nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}
		if err := service.Logout(c.Context(), session); err != nil {
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrInternalServer)
		}
		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{"logged_out": true})
	}
}

func HandleUserInfo(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		userInfo, err := s.GetUserByID(auth_user.ID)
		if errors.Is(err, ports.ErrNotFound) || (err == nil && userInfo == nil) {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}
		if err != nil {
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrDatabaseError)
		}
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"user": usecases.AuthUserResponse(userInfo),
		}, "User info fetched successfully")
	}
}

func HandleSetUserPreferences(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		owner, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}
		form, _ := c.MultipartForm()
		for _, field := range []string{"id", "enabled"} {
			if (form != nil && len(form.Value[field]) != 1) ||
				(form == nil && len(c.Request().PostArgs().PeekMulti(field)) != 1) {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
		}
		id, err := uuid.Parse(c.FormValue("id"))
		enabled := c.FormValue("enabled")
		if err != nil || id == uuid.Nil || (enabled != "true" && enabled != "false") {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		// The client's optional bit_index is a hint only. The repository
		// resolves the item and its exclusivity from the stored catalog.
		err = s.UpsertUserPreference(c.Context(), owner.ID, id.String(), enabled == "true")
		if errors.Is(err, constants.ErrPreferenceItemNotFound) {
			return utils.SendError(c, fiber.StatusNotFound, constants.ErrPreferenceItemNotFound)
		}
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}
		userInfo, err := s.GetUserByID(owner.ID)
		if err != nil || userInfo == nil || userInfo.ID != owner.ID {
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrDatabaseError)
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"user": usecases.AuthUserResponse(userInfo),
		}, "User preferences updated successfully")
	}
}

func HandleFetchStories(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		stories, err := s.GetAllStories(filters)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"stories": stories.Posts,
			"cursor":  stories.Cursor,
		}, "Stories fetched successfully")
	}
}

func HandleFetchNearbyUsers(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {

		auth_user, _ := middleware.GetAuthenticatedUser(c)

		filters, err := ParseFilters(c, auth_user)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		c.Set(fiber.HeaderCacheControl, "private, no-store")
		users, lastDistance, err := s.FetchNearbyUsers(filters)
		if errors.Is(err, constants.ErrDistanceCursorRequired) {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		if err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return utils.SendError(c, fiber.StatusGatewayTimeout, constants.ErrRequestTimeout)
			}
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
		}

		var cursorObj *types.Cursor
		if len(users) > 0 && len(users) == filters.Limit {
			last := users[len(users)-1]
			nextCursor, err := types.NewPublicIDDistanceCursor(int64(last.PublicID), lastDistance)
			if err != nil {
				return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
			}
			cursorObj = &types.Cursor{
				Next:     nextCursor,
				Distance: lastDistance,
			}
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, map[string]interface{}{
			"users":  users,
			"cursor": cursorObj,
		}, "Users fetched successfully")
	}
}

func HandleFollow(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		// Form verisini Fiber'de c.FormValue ile alıyoruz
		followeeIDStr := c.FormValue("followee_id")
		if followeeIDStr == "" {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		followeeID, err := strconv.ParseInt(followeeIDStr, 10, 64)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		followerID := auth_user.PublicID
		if followeeID == 0 || followerID == 0 || followeeID == followerID {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid followee ID")
		}

		status, err := s.Follow(c.Context(), followerID, followeeID)
		if err != nil {
			return userInteractionError(c, err)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, "User followed successfully")
	}
}

func HandleUnfollow(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {

		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		followeeIDStr := c.FormValue("followee_id")
		if followeeIDStr == "" {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		followeeID, err := strconv.ParseInt(followeeIDStr, 10, 64)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		followerID := auth_user.PublicID
		if followeeID == 0 || followerID == 0 || followeeID == followerID {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid followee ID")
		}

		status, err := s.Unfollow(c.Context(), followerID, followeeID)
		if err != nil {
			return userInteractionError(c, err)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, "User unfollowed successfully")
	}
}

func HandleToggleFollow(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {

		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		followeeIDStr := c.FormValue("followee_id")
		if followeeIDStr == "" {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		followeeID, err := strconv.ParseInt(followeeIDStr, 10, 64)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		followerID := auth_user.PublicID
		if followeeID == 0 || followerID == 0 || followeeID == followerID {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid followee ID")
		}

		status, err := s.ToggleFollow(c.Context(), followerID, followeeID)
		if err != nil {
			return userInteractionError(c, err)
		}

		message := "User unfollowed successfully"
		if status {
			message = "User followed successfully"
		}

		user, err := s.GetUserByID(auth_user.ID)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
			"user":   usecases.AuthUserResponse(user),
		}, message)
	}
}

func HandleGetUsersStartingWith(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		searchStr := strings.TrimSpace(getParam(c, "query"))
		limit := 15
		if searchStr == "" {
			return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
				"users": []types.PublicUserSummary{},
			}, "Users fetched successfully")
		}

		if len([]rune(searchStr)) > 120 {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		viewer, _ := middleware.GetAuthenticatedUser(c)
		users, err := s.SearchPublicUsers(types.Filter{AuthUser: actorFromUser(viewer), Context: c.Context(), Search: &searchStr, Limit: limit})
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"users": users,
		}, "Users fetched successfully")
	}
}

func HandleUpdateUserProfile(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)

		}

		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "invalid form data")
		}

		settings := make(map[string]*bool)
		for _, key := range []string{"hide_online_status", "hide_nearby", "mute_chat_notifications", "mute_push_notifications"} {
			values, present := form.Value[key]
			if !present {
				continue
			}
			if len(values) != 1 || (values[0] != "true" && values[0] != "false") {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
			enabled := values[0] == "true"
			settings[key] = &enabled
		}
		user, err := s.UpdateUserProfile(c.Context(), *auth_user, usecases.UpdateUserProfileInput{
			HideOnlineStatus:      settings["hide_online_status"],
			HideNearby:            settings["hide_nearby"],
			MuteChatNotifications: settings["mute_chat_notifications"],
			MutePushNotifications: settings["mute_push_notifications"],

			UserName:                multipartValue(form.Value, "username"),
			Password:                multipartValue(form.Value, "password"),
			CurrentPassword:         multipartValue(form.Value, "current_password"),
			NewPassword:             multipartValue(form.Value, "new_password"),
			NewPasswordConfirmation: multipartValue(form.Value, "new_password_confirmation"),
			Email:                   multipartValue(form.Value, "email"),
			DisplayName:             multipartValue(form.Value, "displayname"),
			Bio:                     multipartValue(form.Value, "bio"),
			Website:                 multipartValue(form.Value, "website"),
			DateOfBirth:             multipartValue(form.Value, "date_of_birth"),
			PrivacyLevel:            multipartValue(form.Value, "privacy_level"),
			LocationContentableType: multipartValue(form.Value, "location[contentable_type]"),
			LocationCountryCode:     multipartValue(form.Value, "location[country_code]"),
			LocationAddress:         multipartValue(form.Value, "location[address]"),
			LocationCity:            multipartValue(form.Value, "location[city]"),
			LocationCountry:         multipartValue(form.Value, "location[country]"),
			LocationRegion:          multipartValue(form.Value, "location[region]"),
			LocationTimezone:        multipartValue(form.Value, "location[timezone]"),
			LocationDisplay:         multipartValue(form.Value, "location[display]"),
			LocationLatitude:        multipartValue(form.Value, "location[latitude]"),
			LocationLongitude:       multipartValue(form.Value, "location[longitude]"),
		})
		if err != nil {
			status, code, safeMessage := profileUpdateHTTPError(err)
			if safeMessage != "" {
				return utils.SendErrorWithMessage(c, status, code, safeMessage)
			}
			return utils.SendError(c, status, code)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"user":    usecases.AuthUserResponse(user),
			"success": true,
		}, "User profile updated successfully")
	}
}

func profileUpdateHTTPError(err error) (status int, code constants.ErrorCode, safeMessage string) {
	switch {
	case errors.Is(err, usecases.ErrUsernameAlreadyExists):
		return fiber.StatusConflict, constants.ErrUsernameTaken, err.Error()
	case errors.Is(err, usecases.ErrEmailAlreadyExists):
		return fiber.StatusConflict, constants.ErrInvalidInput, err.Error()
	case errors.Is(err, usecases.ErrInvalidCurrentPassword):
		return fiber.StatusUnauthorized, constants.ErrInvalidPassword, ""
	case errors.Is(err, ports.ErrNotFound):
		return fiber.StatusNotFound, constants.ErrUserNotFound, ""
	case errors.Is(err, context.DeadlineExceeded):
		return fiber.StatusGatewayTimeout, constants.ErrRequestTimeout, ""
	case isProfileValidationError(err):
		return fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error()
	default:
		return fiber.StatusInternalServerError, constants.ErrDatabaseError, ""
	}
}

func isProfileValidationError(err error) bool {
	for _, validationError := range []error{
		usecases.ErrLegacyPasswordField,
		usecases.ErrLocationCoordinates,
		usecases.ErrInvalidLocationOwner,
		domainuser.ErrInvalidBirthDate,
		domainuser.ErrFutureBirthDate,
		domainuser.ErrMinimumAge,
		domainuser.ErrNewPasswordLength,
		domainuser.ErrInvalidEmail,
		domainuser.ErrInvalidWebsite,
		domainuser.ErrInvalidPrivacyLevel,
		domainuser.ErrInvalidLatitude,
		domainuser.ErrInvalidLongitude,
		domainuser.ErrCurrentPasswordRequired,
		domainuser.ErrPasswordConfirmationMismatch,
	} {
		if errors.Is(err, validationError) {
			return true
		}
	}
	return false
}

func HandleFetchUserEngagements(s *usecases.UserService) fiber.Handler {
	return HandleUserRelationshipList(s, "")
}

func HandleUserRelationshipList(s *usecases.UserService, fixedKind string) fiber.Handler {
	return func(c fiber.Ctx) error {
		c.Set(fiber.HeaderCacheControl, "private, no-store")
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		engagement_type := fixedKind
		if engagement_type == "" {
			engagement_type = requestField(c, "engagement_type")
		}
		engageeIdStr := requestField(c, "user_id")
		if engageeIdStr == "" {
			engageeIdStr = strconv.FormatInt(auth_user.PublicID, 10)
		}
		engageeId, err := strconv.ParseInt(engageeIdStr, 10, 64)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid engagee ID")
		}

		cursor, err := parseMatchListCursor(requestField(c, "cursor"))
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid cursor format.")
		}

		limit := 100 // default limit
		limitStr := requestField(c, "limit")
		if limitStr != "" {
			parsedLimit, err := strconv.Atoi(limitStr)
			if err != nil || parsedLimit <= 0 {
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid limit value")
			}
			limit = parsedLimit
		}

		engageeUser, err := s.GetUserByPublicID(c.Context(), engageeId)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrUserNotFound)
		}

		engagementKind := models.EngagementKind(engagement_type)
		if !engagementKind.IsValid() {
			return utils.SendErrorWithMessage(
				c,
				fiber.StatusBadRequest,
				constants.ErrInvalidEngagementKind,
				constants.ErrInvalidEngagementKind.String(),
			)
		}

		engagements, nextCursor, err := s.FetchUserEngagements(c.Context(), auth_user, engageeUser.ID, models.EngagementContentableTypeUser, engagementKind, cursor, limit)
		if err != nil {
			if errors.Is(err, usecases.ErrPrivateViewEngagements) || errors.Is(err, usecases.ErrPrivateEngagements) {
				return utils.SendErrorWithMessage(c, fiber.StatusForbidden, constants.ErrUnauthorized, err.Error())
			}
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrEngagementNotFound, "Engagement not found")
		}
		prevCursorToken, nextCursorToken, err := encodeSocialCursorPair(cursor, nextCursor)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInternalServer, err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"engagements": engagements,
			"cursor": fiber.Map{
				"prev": prevCursorToken,
				"next": nextCursorToken,
			},
		}, "Engagements fetched successfully")
	}
}

func HandleUserViewProfile(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		authUser, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		publicID, err := strconv.ParseInt(c.FormValue("public_id"), 10, 64)
		if err != nil || publicID <= 0 {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "Invalid profile public ID")
		}

		counted, err := s.ViewProfile(c.Context(), authUser, publicID)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusNotFound, constants.ErrUserNotFound, err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{"counted": counted}, "Profile viewed successfully")
	}
}

func HandleUserLike(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		likeeIdStr := c.FormValue("likee_id")
		if likeeIdStr == "" {
			likeeIdStr = c.FormValue("user_id")
		}
		if likeeIdStr == "" {
			likeeIdStr = c.Query("likee_id")
		}
		if likeeIdStr == "" {
			likeeIdStr = c.Query("user_id")
		}

		likerId := auth_user.PublicID
		likeeId, err := strconv.ParseInt(likeeIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if likerId == 0 || likeeId == 0 || likeeId == likerId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		_, status, err := s.Like(c.Context(), *auth_user, likerId, likeeId)
		if err != nil {
			return userInteractionError(c, err)
		}

		message := "User liked successfully"
		if !status {
			message = "User unliked successfully"
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, message)
	}
}

func HandleUserDislike(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		// Fiber'da ParseForm yok, c.FormValue kullanılır
		likeeIdStr := c.FormValue("likee_id")
		likerId := auth_user.PublicID
		likeeId, err := strconv.ParseInt(likeeIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if likeeId == 0 || likerId == 0 || likeeId == likerId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		_, status, err := s.Dislike(c.Context(), *auth_user, likerId, likeeId)
		if err != nil {
			return userInteractionError(c, err)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, "User disliked successfully")
	}
}

func HandleUserToggleLikeDislike(s *usecases.UserService, isLike bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		likeeIdStr := c.FormValue("likee_id")
		likerId := auth_user.PublicID
		likeeId, err := strconv.ParseInt(likeeIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if likerId == 0 || likeeId == 0 || likeeId == likerId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		_, status, err := s.ToggleLike(c.Context(), *auth_user, likerId, likeeId, isLike)
		if err != nil {
			return userInteractionError(c, err)
		}

		var message string
		if status {
			if isLike {
				message = "User liked successfully"
			} else {
				message = "User disliked successfully"
			}
		} else {
			if isLike {
				message = "User unliked successfully"
			} else {
				message = "User undisliked successfully"
			}
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, message)
	}
}

func HandleUserBlock(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		blockedIdStr := c.FormValue("blocked_id")
		blockerId := auth_user.PublicID
		blockedId, err := strconv.ParseInt(blockedIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if blockerId == 0 || blockedId == 0 || blockerId == blockedId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		status, err := s.Block(c.Context(), *auth_user, blockerId, blockedId)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrDatabaseError)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, "User blocked successfully")
	}
}

func HandleUserUnblock(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		blockedIdStr := c.FormValue("blocked_id")
		blockerId := auth_user.PublicID
		blockedId, err := strconv.ParseInt(blockedIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if blockerId == 0 || blockedId == 0 || blockerId == blockedId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		status, err := s.Unblock(c.Context(), *auth_user, blockerId, blockedId)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrDatabaseError)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, "User unblocked successfully")
	}
}

func HandleUserToggleBlock(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {

		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		blockedIdStr := c.FormValue("blocked_id")
		blockerId := auth_user.PublicID
		blockedId, err := strconv.ParseInt(blockedIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if blockerId == 0 || blockedId == 0 || blockerId == blockedId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		status, err := s.ToggleBlock(c.Context(), *auth_user, blockerId, blockedId)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrDatabaseError)
		}

		var message string
		if status {
			message = "User blocked successfully"
		} else {
			message = "User unblocked successfully"
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, message)
	}
}

func HandleUserToggleSubscribe(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {

		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		subscribedIdStr := c.FormValue("subscribed_id")
		subscriberId := auth_user.PublicID
		subscribedId, err := strconv.ParseInt(subscribedIdStr, 10, 64)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		if subscriberId == 0 || subscribedId == 0 || subscriberId == subscribedId {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}

		status, err := s.ToggleSubscribe(c.Context(), *auth_user, subscriberId, subscribedId)
		if err != nil {
			return userInteractionError(c, err)
		}

		var message string
		if status {
			message = "User subscribed successfully"
		} else {
			message = "User unsubscribed successfully"
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"status": status,
		}, message)
	}
}

func HandleUserNotifications(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {

		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok || auth_user == nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		limit := 100 // default limit
		limitStr := requestField(c, "limit")
		if limitStr != "" {
			parsedLimit, err := strconv.Atoi(limitStr)
			if err != nil || parsedLimit <= 0 || parsedLimit > constants.MAXIMUM_LIMIT {
				return utils.SendError(c, fiber.StatusBadRequest, "Invalid limit value")
			}
			limit = parsedLimit
		}

		cursor, err := parseMatchListCursor(requestField(c, "cursor"))
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, "Invalid cursor format.")
		}

		notifications, nextCursor, err := s.FetchUserNotifications(c.Context(), auth_user, cursor, limit)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, "Failed to fetch notifications")
		}
		prevCursorToken, nextCursorToken, err := encodeSocialCursorPair(cursor, nextCursor)
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, "Failed to encode cursor")
		}

		inbox := make([]usecases.NotificationView, 0, len(notifications))
		for _, item := range notifications {
			inbox = append(inbox, usecases.InboxNotification(item, auth_user.PublicID))
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"notifications": inbox,
			"cursor": fiber.Map{
				"prev": prevCursorToken,
				"next": nextCursorToken,
			},
		}, "Notifications fetched successfully")
	}
}

func HandleUserDelete(s *usecases.UserService) fiber.Handler {
	return func(c fiber.Ctx) error {
		if c.Method() != fiber.MethodPost {
			return c.SendStatus(fiber.StatusMethodNotAllowed)
		}

		auth_user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUnauthorized)
		}

		if auth_user == nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		filters := types.Filter{
			AuthUser: actorFromUser(auth_user),
			Context:  c.Context(),
			UserUUID: auth_user.ID,
		}
		delUserError := s.DeleteUser(filters)
		if errors.Is(delUserError, constants.ErrBillingUnavailable) || errors.Is(delUserError, constants.ErrBillingConflict) {
			return utils.SendError(c, fiber.StatusServiceUnavailable, constants.ErrBillingUnavailable)
		}
		if delUserError != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, "Failed to delete user")
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{}, "User deleted successfully")
	}
}
