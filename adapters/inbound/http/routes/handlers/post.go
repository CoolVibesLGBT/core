package handlers

import (
	"context"
	"core/adapters/inbound/http/middleware"
	upload "core/adapters/media"
	"core/application/ports"
	"core/application/types"
	usecases "core/application/usecases"
	"core/constants"
	domainpost "core/domain/post"
	domainuser "core/domain/user"
	domainwallet "core/domain/wallet"
	postmodel "core/models/post"
	postpayloads "core/models/post/payloads"
	"core/utils"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type PostHandler struct {
	service *usecases.PostService
}

var strictTipAmountPattern = regexp.MustCompile(`^(?:0|[1-9][0-9]{0,19})(?:\.[0-9]{1,18})?$`)

func parseTipAmount(raw string) (decimal.Decimal, error) {
	value := strings.TrimSpace(raw)
	if !strictTipAmountPattern.MatchString(value) {
		return decimal.Zero, domainwallet.ErrAmountOutOfRange
	}
	amount, err := decimal.NewFromString(value)
	if err != nil {
		return decimal.Zero, domainwallet.ErrInvalidAmount
	}
	if err := domainwallet.ValidateTipAmount(amount); err != nil {
		return decimal.Zero, err
	}
	return amount, nil
}

func parsePollChoiceID(raw string) (uuid.UUID, error) {
	value := strings.TrimSpace(raw)
	if parsed, err := uuid.Parse(value); err == nil {
		// Backward compatibility for clients holding a pre-projection response.
		return parsed, nil
	}
	decoded, err := types.DecodeOpaqueID("pc", value)
	if err != nil {
		return uuid.Nil, err
	}
	return uuid.UUID(decoded), nil
}

func isPollCreationValidationError(err error) bool {
	return errors.Is(err, domainpost.ErrPollQuestionRequired) ||
		errors.Is(err, domainpost.ErrPollOptionsRequired) ||
		errors.Is(err, domainpost.ErrDuplicatePollOption) ||
		errors.Is(err, domainpost.ErrInvalidPollMaximum) ||
		errors.Is(err, domainpost.ErrInvalidPollKind) ||
		errors.Is(err, domainpost.ErrInvalidPollChoiceData)
}

func NewPostHandler(service *usecases.PostService) *PostHandler {
	return &PostHandler{service: service}
}

func HandleCreate(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		form, err := c.MultipartForm()
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidForm)
		}

		formParams := form.Value
		images := form.File["images[]"]
		videos := form.File["videos[]"]

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		postKind := postmodel.PostKindStatus

		if kind := c.FormValue("kind"); kind != "" && postmodel.IsValidPostKind(kind) {
			postKind = postmodel.PostKind(kind)
		}

		post, err := s.CreatePost(c.Context(), formParams, upload.FromMultipartFiles(images, videos), user, postKind)
		if err != nil {
			if isPollCreationValidationError(err) || errors.Is(err, constants.ErrPostLocationCoordinates) || errors.Is(err, constants.ErrInvalidInput) {
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
			}
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrPostCreateFailed)
		}

		return utils.SendSuccess(c, fiber.StatusCreated, post)
	}
}

func HandleVote(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		choiceIdStr := c.FormValue("choice_id")
		weightStr := c.FormValue("weight")
		rankStr := c.FormValue("rank")

		choiceId, err := parsePollChoiceID(choiceIdStr)
		if err != nil {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrChoiceIDInvalid)
		}

		weight := 1
		if weightStr != "" {
			weight, err = strconv.Atoi(weightStr)
			if err != nil || weight <= 0 {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrWeightInvalid)
			}
		}

		rank := 0
		if rankStr != "" {
			rank, err = strconv.Atoi(rankStr)
			if err != nil || rank < 0 {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrRankInvalid)
			}
		}

		err = s.Vote(c.Context(), choiceId, weight, rank, user.ID)
		if err != nil {
			if errors.Is(err, domainpost.ErrInvalidPollKind) ||
				errors.Is(err, domainpost.ErrPollSelectionLimit) ||
				errors.Is(err, domainpost.ErrInvalidPollWeight) ||
				errors.Is(err, domainpost.ErrInvalidPollRank) ||
				errors.Is(err, domainpost.ErrDuplicatePollRank) ||
				errors.Is(err, domainpost.ErrInvalidPollChoiceData) {
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrVoteFailed, err.Error())
			}
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrVoteFailed)
		}

		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{
			"message": "Vote registered successfully",
		})
	}
}

func HandlePostEventRSVP(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		authUser, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		postID, err := strconv.ParseInt(c.FormValue("post_id"), 10, 64)
		if err != nil || postID <= 0 {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "invalid post_id")
		}

		rawStatus := strings.ToLower(strings.TrimSpace(c.FormValue("status")))
		var status *postpayloads.EventAttendanceStatus
		if rawStatus != "" && rawStatus != "clear" && rawStatus != "none" {
			parsed, valid := postpayloads.ParseEventAttendanceStatus(rawStatus)
			if !valid || string(parsed) != rawStatus {
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "status must be going, not_going, maybe, or clear")
			}
			status = &parsed
		}

		result, err := s.SetEventRSVP(c.Context(), postID, authUser, status)
		if err != nil {
			switch {
			case errors.Is(err, postpayloads.ErrEventNotFound):
				return utils.SendErrorWithMessage(c, fiber.StatusNotFound, constants.ErrPostNotFound, err.Error())
			case errors.Is(err, postpayloads.ErrEventClosed), errors.Is(err, postpayloads.ErrEventAtCapacity):
				return utils.SendErrorWithMessage(c, fiber.StatusConflict, constants.ErrInvalidAction, err.Error())
			default:
				return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInternalServer, err.Error())
			}
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, result, "Event RSVP updated successfully")
	}
}

func HandlePostDelete(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		if err := s.Delete(filters); err != nil {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrPostDeleteFailed)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, nil, "Post deleted successfully")
	}
}

func HandlePostLike(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		// authenticated user
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		// do like
		err = s.Like(filters)
		if err != nil {
			return postInteractionError(c, err, constants.ErrInvalidInput)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, nil, "Post liked successfully")
	}
}

func HandlePostBanana(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		err = s.Banana(filters)
		if err != nil {
			return postInteractionError(c, err, constants.ErrInvalidInput)
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, nil, "Post banana successfully")
	}
}

func HandlePostDislike(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		err = s.Dislike(filters)
		if err != nil {
			return postInteractionError(c, err, constants.ErrFailedToDislikePost)
		}
		return utils.SendSuccess(c, fiber.StatusOK, fiber.Map{
			"success": true,
		})
	}
}

func HandlePostBookmark(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		err = s.Bookmark(filters)
		if err != nil {
			return postInteractionError(c, err, constants.ErrFailedToBookmarkPost)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, nil, "Post bookmarked successfully")
	}
}

func HandlePostReport(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		postIdStr := requestField(c, "post_id")
		if postIdStr == "" {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrPostNotFound)
		}

		postId, err := strconv.ParseInt(postIdStr, 10, 64)
		if err != nil || postId <= 0 {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrPostNotFound)
		}

		kind, description := reportFields(c)
		if kind == "" {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, ports.ErrInvalidReportKind.Error())
		}
		if err := validateReportFields(kind, description); err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		err = s.Report(c.Context(), postId, kind, description, user)
		if err != nil {
			switch {
			case errors.Is(err, ports.ErrInvalidReportKind):
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
			case errors.Is(err, ports.ErrReportTargetNotFound):
				return utils.SendError(c, fiber.StatusNotFound, constants.ErrPostNotFound)
			default:
				return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrDatabaseError)
			}
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, nil, "Post reported successfully")
	}
}

func HandlePostView(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		//todo:without middleware
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		counted, err := s.View(filters)
		if err != nil {
			return postInteractionError(c, err, constants.ErrInvalidInput)
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{"counted": counted}, "Post viewed successfully")
	}
}

func HandlePostTip(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}

		// A transfer has one target, one amount and one retry key. Reject
		// ambiguous values before a repository can perform any writes.
		form, _ := c.MultipartForm()
		for _, name := range []string{"post_id", "amount", "idempotency_key"} {
			if len(c.Request().URI().QueryArgs().PeekMulti(name)) > 0 ||
				(form != nil && len(form.Value[name]) > 1) ||
				(form == nil && len(c.Request().PostArgs().PeekMulti(name)) > 1) {
				return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
			}
		}
		postId, err := strconv.ParseInt(c.FormValue("post_id"), 10, 64)
		if err != nil || postId <= 0 {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		amount, err := parseTipAmount(c.FormValue("amount"))
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "invalid amount: "+err.Error())
		}
		idempotencyKey := strings.TrimSpace(c.Get("Idempotency-Key"))
		formKey := strings.TrimSpace(c.FormValue("idempotency_key"))
		if len(c.Request().Header.PeekAll("Idempotency-Key")) > 1 ||
			(idempotencyKey != "" && formKey != "" && idempotencyKey != formKey) {
			return utils.SendError(c, fiber.StatusBadRequest, constants.ErrInvalidInput)
		}
		if idempotencyKey == "" {
			idempotencyKey = formKey
		}
		balance, err := s.Tip(c.Context(), postId, user, amount, idempotencyKey)
		if err != nil {
			if errors.Is(err, domainwallet.ErrIdempotencyKeyRequired) ||
				errors.Is(err, domainwallet.ErrInvalidIdempotencyKey) ||
				errors.Is(err, domainwallet.ErrInvalidAmount) ||
				errors.Is(err, domainwallet.ErrAmountBelowMinimum) ||
				errors.Is(err, domainwallet.ErrAmountOutOfRange) {
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
			}
			if errors.Is(err, domainwallet.ErrTransferBlocked) || errors.Is(err, domainwallet.ErrTransferUnavailable) {
				return utils.SendError(c, fiber.StatusForbidden, constants.ErrInvalidAction)
			}
			switch err.Error() {
			case constants.ErrInsufficientBalance.String(), constants.ErrCannotTipOwnPost.String():
				return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
			case constants.ErrPostNotFound.String(), constants.ErrUserNotFound.String():
				return utils.SendError(c, fiber.StatusNotFound, constants.ErrPostNotFound)
			}
			if errors.Is(err, domainwallet.ErrIdempotencyConflict) {
				return utils.SendErrorWithMessage(c, fiber.StatusConflict, constants.ErrInvalidAction, err.Error())
			}
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidAction, "Failed to tip post.")
		}

		if balance == nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrInternalServer)
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"post_id":         strconv.FormatInt(postId, 10),
			"amount":          amount.String(),
			"balance":         balance.String(),
			"idempotency_key": idempotencyKey,
		}, "Post tipped successfully")
	}
}

func HandleFetchPost(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		var post *types.PublicPost

		switch {
		case filters.PostID > 0:
			post, err = s.GetPostByPublicID(filters.PostID, filters.AuthUser)

		case filters.PostUUID != uuid.Nil:
			post, err = s.GetPostByID(filters.PostUUID, filters.AuthUser)

		case filters.Slug != nil && *filters.Slug != "":
			post, err = s.GetPostBySlug(filters)

		default:
			return utils.SendErrorWithMessage(
				c,
				fiber.StatusBadRequest,
				constants.ErrPostNotFound,
				"no valid identifier provided",
			)
		}

		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return utils.SendErrorWithMessage(c, fiber.StatusNotFound, constants.ErrPostNotFound, "post not found")
			}
			return utils.SendErrorWithMessage(
				c,
				fiber.StatusInternalServerError,
				constants.ErrPostNotFound,
				"failed to get post: "+err.Error(),
			)
		}

		if post == nil {
			return utils.SendErrorWithMessage(
				c,
				fiber.StatusNotFound,
				constants.ErrPostNotFound,
				"post not found",
			)
		}
		if post.PostKind == string(postmodel.PostKindMessage) || (post.ContentableType != nil && *post.ContentableType == string(postmodel.PostKindChat)) {
			// Chat messages are only available through authenticated chat actions;
			// the public post endpoint must never bypass recipient sanitization.
			return utils.SendErrorWithMessage(c, fiber.StatusNotFound, constants.ErrPostNotFound, "post not found")
		}

		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrPostNotFound, "failed to get post: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, post, "Post fetched successfully")
	}
}

func HandleGetByID(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		post, err := s.GetPostByPublicID(filters.PostID, filters.AuthUser)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return utils.SendError(c, fiber.StatusNotFound, constants.ErrPostNotFound)
			}
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get post: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, post, "Post fetched successfully")
	}
}

func HandleGetBySlug(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		post, err := s.GetPostBySlug(filters)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return utils.SendError(c, fiber.StatusNotFound, constants.ErrPostNotFound)
			}
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get post: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, post, "Post fetched successfully")
	}
}

func HandleGetByPublicID(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		post, err := s.GetPostByPublicID(filters.PostID, filters.AuthUser)
		if err != nil {
			if errors.Is(err, ports.ErrNotFound) {
				return utils.SendError(c, fiber.StatusNotFound, constants.ErrPostNotFound)
			}
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get post: "+err.Error())
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, post, "Post fetched successfully")
	}
}

func HandleTimeline(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		result, err := s.GetTimeline(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get timeline: "+err.Error())
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, result, "Timeline fetched successfully")
	}
}

func HandleSearchPost(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		result, err := s.SearchPost(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to search: "+err.Error())
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, result, "Successfully")
	}
}

func HandleTimelineVibes(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		result, err := s.GetTimelineVibes(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get timeline: "+err.Error())
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, result, "Timeline fetched successfully")
	}
}

func HandleGetPostsByUser(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		posts, err := s.GetPostsByUserID(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get posts: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, posts, "Posts fetched successfully")
	}
}

func HandleGetRepliesByUser(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		posts, err := s.GetUserPostReplies(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get posts: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, posts, "Posts fetched successfully")
	}
}

func HandleGetAllMediasByUser(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		medias, nextCursor, err := s.GetUserMedias(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get medias: "+err.Error())
		}

		var nextCursorStr *string
		if nextCursor != nil {
			nextCursorStr, err = types.NewPublicIDCursor(*nextCursor)
			if err != nil {
				return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to encode cursor: "+err.Error())
			}
		}

		response := fiber.Map{
			"medias":   medias,
			"cursor":   nextCursorStr,
			"has_more": nextCursor != nil,
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, response, "Medias fetched successfully")
	}
}

func HandleGetAllLikesByUser(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {
		idStr := c.FormValue("id")
		if idStr == "" {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "missing post id")
		}

		id, err := uuid.Parse(idStr)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, "invalid uuid")
		}

		viewer, _ := middleware.GetAuthenticatedUser(c)
		post, err := s.GetPostByID(id, actorFromUser(viewer))
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get post: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, post, "Post fetched successfully")
	}
}

func HandleGetUserPostCollection(s *usecases.PostService, bookmarks bool) fiber.Handler {
	return func(c fiber.Ctx) error {
		user, ok := middleware.GetAuthenticatedUser(c)
		if !ok {
			return utils.SendError(c, fiber.StatusUnauthorized, constants.ErrUserUnauthorized)
		}
		filters, err := ParseFilters(c, user)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		posts, err := s.GetUserPostCollection(filters, bookmarks)
		if errors.Is(err, constants.ErrUserUnauthorized) {
			return utils.SendError(c, fiber.StatusForbidden, constants.ErrUserUnauthorized)
		}
		if err != nil {
			return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrPostLookupFailed)
		}
		var next *string
		if len(posts) == filters.Limit && len(posts) > 0 {
			next, err = types.NewPublicIDCursor(int64(posts[len(posts)-1].PublicID))
			if err != nil {
				return utils.SendError(c, fiber.StatusInternalServerError, constants.ErrPostLookupFailed)
			}
		}
		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{"posts": posts, "cursor": next, "has_more": next != nil}, "Posts fetched successfully")
	}
}

func HandleGetTrends(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}

		hashtags, err := s.GetRecentHashtags(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get trends: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"trends":      hashtags,
			"last_update": time.Now(),
		}, "Trends fetched successfully")
	}
}

func HandleGetCategories(s *usecases.PostService) fiber.Handler {
	return func(c fiber.Ctx) error {

		viewer, _ := middleware.GetAuthenticatedUser(c)
		filters, err := ParseFilters(c, viewer)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusBadRequest, constants.ErrInvalidInput, err.Error())
		}
		categories, err := s.GetPillarsWithClusters(filters)
		if err != nil {
			return utils.SendErrorWithMessage(c, fiber.StatusInternalServerError, constants.ErrInvalidInput, "failed to get trends: "+err.Error())
		}

		return utils.SendSuccessWithMessage(c, fiber.StatusOK, fiber.Map{
			"categories":  categories,
			"last_update": time.Now(),
		}, "Categories fetched successfully")
	}
}

func postInteractionError(c fiber.Ctx, err error, fallback constants.ErrorCode) error {
	switch {
	case errors.Is(err, domainuser.ErrInteractionBlocked):
		return utils.SendError(c, fiber.StatusForbidden, constants.ErrPermissionDenied)
	case errors.Is(err, domainuser.ErrInteractionUnavailable), errors.Is(err, constants.ErrPostPublicIDNotFound), errors.Is(err, constants.ErrPostNotFound):
		return utils.SendError(c, fiber.StatusNotFound, constants.ErrPostNotFound)
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, context.Canceled):
		return utils.SendError(c, fiber.StatusGatewayTimeout, constants.ErrRequestTimeout)
	default:
		return utils.SendError(c, fiber.StatusInternalServerError, fallback)
	}
}
