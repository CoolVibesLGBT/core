package handlers

import (
	"bytes"
	"context"
	"core/application/ports"
	"core/application/types"
	usecases "core/application/usecases"
	domainmedia "core/domain/media"
	domainuser "core/domain/user"
	"core/models"
	"core/models/media"
	"core/models/notifications"
	"core/models/post"
	postpayloads "core/models/post/payloads"
	"core/models/taxonomy"
	"core/models/utils"
	"encoding/json"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type handlerPostRepo struct {
	ports.PostRepository
	createContentableType string
	createFileCount       int
	createdID             uuid.UUID
	likeFilter            types.Filter
	storiesFilter         types.Filter
	eventRSVPPostID       int64
	eventRSVPUserID       uuid.UUID
	eventRSVPStatus       *postpayloads.EventAttendanceStatus
	reportPostID          int64
	reportKind            string
	reportDescription     string
	reportAuthUser        *models.User
}

func (r *handlerPostRepo) CreateContentablePost(ctx context.Context, values map[string][]string, files []*domainmedia.UploadedFile, author *models.User, contentableType string, contentableID *uuid.UUID) (*post.Post, error) {
	r.createContentableType = contentableType
	r.createFileCount = len(files)
	r.createdID = uuid.New()
	return &post.Post{ID: r.createdID, PublicID: 1001, PostKind: post.PostKind(contentableType), AuthorID: author.ID}, nil
}

func (r *handlerPostRepo) FindPublicPostByID(id uuid.UUID, viewer *types.Actor) (*types.PublicPost, error) {
	return &types.PublicPost{ID: 1001, PublicID: 1001, PostKind: r.createContentableType}, nil
}

func (r *handlerPostRepo) FindPublicPostByIDIncludingUnpublished(id uuid.UUID) (*types.PublicPost, error) {
	return r.FindPublicPostByID(id, nil)
}

func (r *handlerPostRepo) Like(filters types.Filter) error {
	r.likeFilter = filters
	return nil
}

func (r *handlerPostRepo) SetEventRSVP(ctx context.Context, postPublicID int64, userID uuid.UUID, status *postpayloads.EventAttendanceStatus) (*postpayloads.EventRSVPResult, error) {
	r.eventRSVPPostID = postPublicID
	r.eventRSVPUserID = userID
	r.eventRSVPStatus = status
	return &postpayloads.EventRSVPResult{
		Status: status,
		Counts: postpayloads.EventAttendanceCounts{Going: 1},
	}, nil
}

func (r *handlerPostRepo) FetchPublicPostsByKind(filters types.Filter) (types.PublicPostPage, error) {
	r.storiesFilter = filters
	cursor, _ := types.NewPublicIDCursor(1001)
	return types.PublicPostPage{
		Posts:  []types.PublicPost{{ID: 1001, PublicID: 1001, PostKind: string(filters.PostKind)}},
		Cursor: cursor,
	}, nil
}

func (r *handlerPostRepo) Report(ctx context.Context, postID int64, kind string, description string, authUser *models.User) error {
	r.reportPostID = postID
	r.reportKind = kind
	r.reportDescription = description
	r.reportAuthUser = authUser
	return nil
}

type handlerUserRepo struct {
	ports.UserRepository
	byPublicID    map[int64]*models.User
	deletedFilter types.Filter
	reportUserID  int64
	reportKind    string
	reportDetails string
	reportAuth    *models.User
}

func (r *handlerUserRepo) GetUserUUIDByPublicID(ctx context.Context, publicID int64) (uuid.UUID, error) {
	return uuid.New(), nil
}

func (r *handlerUserRepo) GetUserByPublicIdWithoutRelations(filters types.Filter) (*models.User, error) {
	if user, ok := r.byPublicID[filters.UserID]; ok {
		return user, nil
	}
	return nil, gorm.ErrRecordNotFound
}

func (r *handlerUserRepo) DeleteUser(filters types.Filter) error {
	r.deletedFilter = filters
	return nil
}

func (r *handlerUserRepo) Report(ctx context.Context, userPublicID int64, kind string, description string, authUser *models.User) error {
	r.reportUserID = userPublicID
	r.reportKind = kind
	r.reportDetails = description
	r.reportAuth = authUser
	return nil
}

func (r *handlerUserRepo) GetPreferences() (*models.PreferencesData, error) {
	return &models.PreferencesData{}, nil
}

type handlerMediaRepo struct {
	ports.MediaRepository
}

func (r *handlerMediaRepo) AddMedia(ownerID uuid.UUID, ownerType media.OwnerType, userID uuid.UUID, role media.MediaRole, file *domainmedia.UploadedFile) (*media.Media, error) {
	return &media.Media{ID: uuid.New(), OwnerID: ownerID, OwnerType: ownerType, UserID: userID, Role: role}, nil
}

type handlerEngagementRepo struct {
	ports.EngagementRepository
	toggles           []models.EngagementKind
	reciprocalIntents []domainuser.InteractionStateIntent
	reciprocalState   bool
	reciprocalErr     error
	recordedView      []models.EngagementKind
	getCalls          int
}

func (r *handlerEngagementRepo) ApplyReciprocalUserInteraction(_ context.Context, _ uuid.UUID, _ uuid.UUID, intent domainuser.InteractionStateIntent) (domainuser.InteractionStateTransition, error) {
	r.reciprocalIntents = append(r.reciprocalIntents, intent)
	if r.reciprocalErr != nil {
		return domainuser.InteractionStateTransition{}, r.reciprocalErr
	}
	transition, err := intent.Transition(r.reciprocalState)
	if err == nil {
		r.reciprocalState = transition.Enabled
	}
	return transition, err
}

func (r *handlerEngagementRepo) ToggleEngagement(ctx context.Context, engagerID uuid.UUID, engageeID uuid.UUID, kind models.EngagementKind, contentableID uuid.UUID, contentableType models.EngagementContentableType) (bool, error) {
	r.toggles = append(r.toggles, kind)
	return true, nil
}

func (r *handlerEngagementRepo) HasUserEngaged(ctx context.Context, engagerID uuid.UUID, engageeID uuid.UUID, kind models.EngagementKind) (bool, error) {
	return true, nil
}

func (r *handlerEngagementRepo) RecordViewOnce(ctx context.Context, engagerID uuid.UUID, engageeID uuid.UUID, kind models.EngagementKind, contentableID uuid.UUID, contentableType models.EngagementContentableType) (bool, error) {
	r.recordedView = append(r.recordedView, kind)
	return true, nil
}

func (r *handlerEngagementRepo) GetEngagements(ctx context.Context, contentableType models.EngagementContentableType, contentableID uuid.UUID, engagementKind models.EngagementKind, cursor *types.MatchListCursor, limit int, viewers ...uuid.UUID) ([]models.EngagementDetail, *types.MatchListCursor, error) {
	r.getCalls++
	return nil, nil, nil
}

type handlerNotificationRepo struct {
	ports.NotificationRepository
}

func (r *handlerNotificationRepo) SendNotificationToUser(ctx context.Context, sender models.User, receiver models.User, notificationType string, notificationTitle string, notificationMessage string, payload notifications.NotificationPayload) error {
	return nil
}

func (r *handlerNotificationRepo) FetchAndMarkShownNotifications(ctx context.Context, userID uuid.UUID, limit int) ([]notifications.Notification, error) {
	return nil, nil
}

func TestHandleCreateUsesRequestedPostKind(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10, DefaultLanguage: "en", Domain: models.CoolVibes}

	resp := performMultipartHandlerRequest(t, HandleCreate(service), authUser, map[string]string{
		"kind":    string(post.PostKindVideo),
		"content": "hello",
	}, nil)

	if resp.StatusCode != fiber.StatusCreated {
		t.Fatalf("expected status 201, got %d", resp.StatusCode)
	}
	if postRepo.createContentableType != string(post.PostKindVideo) {
		t.Fatalf("expected video kind, got %q", postRepo.createContentableType)
	}
}

func TestHandlePostLikeParsesFilterAndAuthUser(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandlePostLike(service)(c)
	})

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("post_id=123"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if postRepo.likeFilter.PostID != 123 {
		t.Fatalf("expected parsed post id 123, got %#v", postRepo.likeFilter)
	}
	if postRepo.likeFilter.AuthUser == nil || postRepo.likeFilter.AuthUser.ID != authUser.ID {
		t.Fatalf("expected auth user in filter, got %#v", postRepo.likeFilter.AuthUser)
	}
}

func TestHandlePostReportAcceptsJSONCanonicalKind(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandlePostReport(service)(c)
	})
	body, _ := json.Marshal(map[string]any{
		"post_id":         123,
		"report_kind_key": models.ReportKindSpam,
		"description":     "automated posts",
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if postRepo.reportPostID != 123 || postRepo.reportKind != models.ReportKindSpam || postRepo.reportDescription != "automated posts" || postRepo.reportAuthUser != authUser {
		t.Fatalf("unexpected report arguments: %#v", postRepo)
	}
}

func TestHandlePostReportRejectsNonPositivePostID(t *testing.T) {
	for _, postID := range []string{"0", "-1"} {
		t.Run(postID, func(t *testing.T) {
			postRepo := &handlerPostRepo{}
			service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
			authUser := &models.User{ID: uuid.New(), PublicID: 10}

			resp := performMultipartHandlerRequest(t, HandlePostReport(service), authUser, map[string]string{
				"post_id":         postID,
				"report_kind_key": models.ReportKindSpam,
			}, nil)
			if resp.StatusCode != fiber.StatusBadRequest {
				t.Fatalf("post_id=%s status = %d, want 400", postID, resp.StatusCode)
			}
			if postRepo.reportPostID != 0 {
				t.Fatalf("post_id=%s reached repository", postID)
			}
		})
	}
}

func TestHandlePostReportAcceptsLegacyReasonAlias(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	resp := performMultipartHandlerRequest(t, HandlePostReport(service), authUser, map[string]string{
		"post_id":     "321",
		"reason":      models.ReportKindHarassment,
		"description": "legacy client",
	}, nil)
	if resp.StatusCode != fiber.StatusOK || postRepo.reportPostID != 321 || postRepo.reportKind != models.ReportKindHarassment {
		t.Fatalf("legacy report failed: status=%d repo=%#v", resp.StatusCode, postRepo)
	}
}

func TestHandlePostReportPreservesLegacyFreeTextReason(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	resp := performMultipartHandlerRequest(t, HandlePostReport(service), authUser, map[string]string{
		"post_id":     "654",
		"reason":      "This account keeps copying my photos",
		"description": "second occurrence",
	}, nil)
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("legacy free-text report status = %d", resp.StatusCode)
	}
	if postRepo.reportKind != models.ReportKindOther || postRepo.reportDescription != "This account keeps copying my photos\nsecond occurrence" {
		t.Fatalf("legacy free-text report arguments = %#v", postRepo)
	}
}

func TestReportFieldLengthValidation(t *testing.T) {
	if err := validateReportFields(models.ReportKindSpam, strings.Repeat("x", maxReportDescriptionLength+1)); err == nil {
		t.Fatal("oversized report description was accepted")
	}
	if err := validateReportFields(strings.Repeat("x", maxReportKindLength+1), "details"); err == nil {
		t.Fatal("oversized report kind was accepted")
	}
}

func TestHandleUserReportAcceptsJSONAndRejectsSelfReport(t *testing.T) {
	userRepo := &handlerUserRepo{}
	service := usecases.NewUserService(userRepo, &handlerPostRepo{}, &handlerMediaRepo{}, &handlerEngagementRepo{}, &handlerNotificationRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandleUserReport(service)(c)
	})
	body, _ := json.Marshal(map[string]any{
		"user_id":         77,
		"report_kind_key": models.ReportKindFakeProfile,
		"description":     "copied identity",
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK || userRepo.reportUserID != 77 || userRepo.reportKind != models.ReportKindFakeProfile || userRepo.reportAuth != authUser {
		t.Fatalf("unexpected user report: status=%d repo=%#v", resp.StatusCode, userRepo)
	}

	selfBody, _ := json.Marshal(map[string]any{"user_id": 10, "report_kind_key": models.ReportKindOther})
	selfReq := httptest.NewRequest(http.MethodPost, "/", bytes.NewReader(selfBody))
	selfReq.Header.Set("Content-Type", "application/json")
	selfResp, err := app.Test(selfReq)
	if err != nil {
		t.Fatalf("self-report request error = %v", err)
	}
	if selfResp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected self-report status 400, got %d", selfResp.StatusCode)
	}
}

func TestHandlePostEventRSVPParsesCanonicalStatusAndAuthUser(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandlePostEventRSVP(service)(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("post_id=123&status=going"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if postRepo.eventRSVPPostID != 123 || postRepo.eventRSVPUserID != authUser.ID || postRepo.eventRSVPStatus == nil || *postRepo.eventRSVPStatus != postpayloads.EventAttendanceGoing {
		t.Fatalf("unexpected RSVP repository args: %#v", postRepo)
	}
}

func TestHandlePostEventRSVPRejectsNonCanonicalStatus(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewPostService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10}

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandlePostEventRSVP(service)(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("post_id=123&status=interested"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusBadRequest {
		t.Fatalf("expected status 400, got %d", resp.StatusCode)
	}
	if postRepo.eventRSVPPostID != 0 {
		t.Fatal("invalid status reached repository")
	}
}

func TestHandleFetchUserViewEngagementsRejectsNonOwner(t *testing.T) {
	owner := &models.User{ID: uuid.New(), PublicID: 20}
	visitor := &models.User{ID: uuid.New(), PublicID: 10}
	engagementRepo := &handlerEngagementRepo{}
	service := usecases.NewUserService(
		&handlerUserRepo{byPublicID: map[int64]*models.User{owner.PublicID: owner}},
		&handlerPostRepo{},
		&handlerMediaRepo{},
		engagementRepo,
		&handlerNotificationRepo{},
	)

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", visitor)
		return HandleFetchUserEngagements(service)(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("user_id=20&engagement_type=view_received"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusForbidden {
		t.Fatalf("expected status 403, got %d", resp.StatusCode)
	}
	if engagementRepo.getCalls != 0 {
		t.Fatalf("private view list reached repository %d times", engagementRepo.getCalls)
	}
}

func TestHandleUserViewProfileReturnsCounted(t *testing.T) {
	viewer := &models.User{ID: uuid.New(), PublicID: 10}
	target := &models.User{ID: uuid.New(), PublicID: 20}
	engagementRepo := &handlerEngagementRepo{}
	service := usecases.NewUserService(
		&handlerUserRepo{byPublicID: map[int64]*models.User{target.PublicID: target}},
		&handlerPostRepo{},
		&handlerMediaRepo{},
		engagementRepo,
		&handlerNotificationRepo{},
	)

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", viewer)
		return HandleUserViewProfile(service)(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("public_id=20"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	var body struct {
		Data struct {
			Counted bool `json:"counted"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !body.Data.Counted || len(engagementRepo.recordedView) != 1 || engagementRepo.recordedView[0] != models.EngagementKindViewReceived {
		t.Fatalf("unexpected profile view result: body=%#v records=%#v", body, engagementRepo.recordedView)
	}
}

func TestHandleUserLikeTogglesUserLike(t *testing.T) {
	authUser := &models.User{ID: uuid.New(), PublicID: 10}
	targetUser := &models.User{ID: uuid.New(), PublicID: 20}
	userRepo := &handlerUserRepo{byPublicID: map[int64]*models.User{
		authUser.PublicID:   authUser,
		targetUser.PublicID: targetUser,
	}}
	engagementRepo := &handlerEngagementRepo{}
	service := usecases.NewUserService(userRepo, &handlerPostRepo{}, &handlerMediaRepo{}, engagementRepo, &handlerNotificationRepo{})

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandleUserLike(service)(c)
	})

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("likee_id=20"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if len(engagementRepo.reciprocalIntents) != 1 {
		t.Fatalf("expected one atomic user-like transition, got %d", len(engagementRepo.reciprocalIntents))
	}
	pair, err := engagementRepo.reciprocalIntents[0].EngagementPair()
	if err != nil || pair.Given != domainuser.EngagementLikeGiven || pair.Received != domainuser.EngagementLikeReceived {
		t.Fatalf("expected atomic like given/received pair, got %+v, %v", pair, err)
	}
}

func TestHandleToggleSubscribeReportsDisabledState(t *testing.T) {
	authUser := &models.User{ID: uuid.New(), PublicID: 10}
	targetUser := &models.User{ID: uuid.New(), PublicID: 20}
	userRepo := &handlerUserRepo{byPublicID: map[int64]*models.User{
		authUser.PublicID:   authUser,
		targetUser.PublicID: targetUser,
	}}
	engagementRepo := &handlerEngagementRepo{reciprocalState: true}
	service := usecases.NewUserService(userRepo, &handlerPostRepo{}, &handlerMediaRepo{}, engagementRepo, &handlerNotificationRepo{})

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandleUserToggleSubscribe(service)(c)
	})
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("subscribed_id=20"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("read response: %v", err)
	}
	if resp.StatusCode != fiber.StatusOK || !bytes.Contains(body, []byte("User unsubscribed successfully")) {
		t.Fatalf("unsubscribe response status=%d body=%s", resp.StatusCode, body)
	}
}

func TestHandleUploadStoryCreatesStoryPostWithFile(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewUserService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{}, &handlerEngagementRepo{}, &handlerNotificationRepo{})
	authUser := &models.User{ID: uuid.New(), PublicID: 10, DefaultLanguage: "en", Domain: models.CoolVibes}

	resp := performMultipartHandlerRequest(t, HandleUploadStory(service), authUser, map[string]string{
		"caption": "story caption",
	}, map[string][]byte{
		"story": []byte("fake-image"),
	})

	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if postRepo.createContentableType != string(post.PostKindStory) {
		t.Fatalf("expected story contentable type, got %q", postRepo.createContentableType)
	}
	if postRepo.createFileCount != 1 {
		t.Fatalf("expected one uploaded file, got %d", postRepo.createFileCount)
	}
}

func TestHandleFetchStoriesReturnsPostsAndCursor(t *testing.T) {
	postRepo := &handlerPostRepo{}
	service := usecases.NewUserService(&handlerUserRepo{}, postRepo, &handlerMediaRepo{}, &handlerEngagementRepo{}, &handlerNotificationRepo{})

	app := fiber.New()
	app.Post("/", HandleFetchStories(service))
	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("limit=5"))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if postRepo.storiesFilter.PostKind != post.PostKindStory {
		t.Fatalf("expected story filter, got %q", postRepo.storiesFilter.PostKind)
	}

	var body struct {
		Data struct {
			Stories []struct {
				PostKind post.PostKind `json:"post_kind"`
			} `json:"stories"`
			Cursor *string `json:"cursor"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if len(body.Data.Stories) != 1 || body.Data.Stories[0].PostKind != post.PostKindStory {
		t.Fatalf("expected story response, got %#v", body.Data.Stories)
	}
	if body.Data.Cursor == nil {
		t.Fatalf("expected cursor in response")
	}
}

func TestHandleUserDeleteUsesAuthenticatedUserID(t *testing.T) {
	authUser := &models.User{ID: uuid.New(), PublicID: 10}
	submittedID := uuid.New()
	userRepo := &handlerUserRepo{}
	service := usecases.NewUserService(userRepo, &handlerPostRepo{}, &handlerMediaRepo{}, &handlerEngagementRepo{}, &handlerNotificationRepo{})

	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		c.Locals("authenticatedUser", authUser)
		return HandleUserDelete(service)(c)
	})

	req := httptest.NewRequest(http.MethodPost, "/", bytes.NewBufferString("user_id="+submittedID.String()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	if resp.StatusCode != fiber.StatusOK {
		t.Fatalf("expected status 200, got %d", resp.StatusCode)
	}
	if userRepo.deletedFilter.UserUUID != authUser.ID {
		t.Fatalf("expected delete user uuid %s, got %s", authUser.ID, userRepo.deletedFilter.UserUUID)
	}
	if userRepo.deletedFilter.AuthUser == nil || userRepo.deletedFilter.AuthUser.ID != authUser.ID {
		t.Fatalf("expected authenticated user in filter, got %#v", userRepo.deletedFilter.AuthUser)
	}
}

func closeHandlerResponse(t *testing.T, response *http.Response) {
	t.Helper()
	if err := response.Body.Close(); err != nil {
		t.Errorf("close response body: %v", err)
	}
}

func performMultipartHandlerRequest(t *testing.T, handler fiber.Handler, authUser *models.User, fields map[string]string, files map[string][]byte) *http.Response {
	t.Helper()
	app := fiber.New()
	app.Post("/", func(c fiber.Ctx) error {
		if authUser != nil {
			c.Locals("authenticatedUser", authUser)
		}
		return handler(c)
	})

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		if err := writer.WriteField(key, value); err != nil {
			t.Fatalf("write field: %v", err)
		}
	}
	for key, content := range files {
		part, err := writer.CreateFormFile(key, key+".jpg")
		if err != nil {
			t.Fatalf("create form file: %v", err)
		}
		if _, err := part.Write(content); err != nil {
			t.Fatalf("write form file: %v", err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(http.MethodPost, "/", &body)
	req.Header.Set("Content-Type", writer.FormDataContentType())
	resp, err := app.Test(req)
	if err != nil {
		t.Fatalf("app.Test() error = %v", err)
	}
	return resp
}

var _ ports.PostRepository = (*handlerPostRepo)(nil)
var _ ports.UserRepository = (*handlerUserRepo)(nil)
var _ ports.MediaRepository = (*handlerMediaRepo)(nil)
var _ ports.EngagementRepository = (*handlerEngagementRepo)(nil)
var _ ports.NotificationRepository = (*handlerNotificationRepo)(nil)

// Keep imported repository model packages referenced by embedded interfaces in older Go toolchains.
var _ = taxonomy.Pillar{}
var _ = decimal.Decimal{}
var _ = utils.Location{}
