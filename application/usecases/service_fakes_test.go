package usecases

import (
	"context"
	"core/application/ports"
	"core/application/types"
	"core/constants"
	domainevents "core/domain/events"
	domainmedia "core/domain/media"
	domainuser "core/domain/user"
	domainwallet "core/domain/wallet"
	"core/models"
	"core/models/chat"
	"core/models/media"
	"core/models/notifications"
	"core/models/post"
	postpayloads "core/models/post/payloads"
	"core/models/taxonomy"
	"core/models/utils"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type fakeCaptchaVerifier struct {
	valid bool
	err   error
	token string
}

func (f *fakeCaptchaVerifier) VerifyCaptcha(ctx context.Context, response string) (bool, error) {
	f.token = response
	return f.valid, f.err
}

type fakePasswordHasher struct {
	hashErr      error
	compareOK    bool
	compareErr   error
	hashedRaw    string
	comparedHash string
	comparedRaw  string
}

func (f *fakePasswordHasher) HashPassword(raw string) (string, error) {
	f.hashedRaw = raw
	if f.hashErr != nil {
		return "", f.hashErr
	}
	return "hashed:" + raw, nil
}

func (f *fakePasswordHasher) ComparePassword(hashed string, raw string) (bool, error) {
	f.comparedHash = hashed
	f.comparedRaw = raw
	return f.compareOK, f.compareErr
}

type fakeTokenIssuer struct {
	token    string
	err      error
	userID   uuid.UUID
	publicID int64
}

func (f *fakeTokenIssuer) GenerateUserToken(userID uuid.UUID, publicID int64) (string, error) {
	f.userID = userID
	f.publicID = publicID
	return f.token, f.err
}

type fakePublicIDGenerator struct {
	next int64
}

func (f *fakePublicIDGenerator) GeneratePublicID() int64 {
	return f.next
}

type fakeEventPublisher struct {
	events []domainevents.Event
	err    error
}

func (f *fakeEventPublisher) Publish(ctx context.Context, events ...domainevents.Event) error {
	f.events = append(f.events, events...)
	return f.err
}

type fakeUserRepository struct {
	ports.UserRepository

	exists              bool
	existsErr           error
	usernameExists      bool
	usernameExistsErr   error
	emailExists         bool
	emailExistsErr      error
	checkedNameOrMail   string
	checkedUsername     string
	checkedEmail        string
	createErr           error
	created             *models.User
	byID                map[uuid.UUID]*models.User
	byNameOrMail        *models.User
	byNameOrMailErr     error
	byPublicID          map[int64]*models.User
	byPublicIDErr       error
	byUUID              map[uuid.UUID]*models.User
	byUUIDErr           error
	byUsername          *models.User
	byUsernameErr       error
	userUUIDByPublicID  map[int64]uuid.UUID
	usersStartingWith   []models.User
	updated             *models.User
	updateErr           error
	profileUpdate       *ports.UserProfileUpdate
	profileUpdateErr    error
	upsertLocation      *utils.Location
	upsertPreference    *upsertPreferenceCall
	deletedFilter       types.Filter
	fetchNearbyFilter   types.Filter
	fetchNearbyUsers    []types.NearbyUser
	fetchNearbyDistance *float64
	fetchLiveFilter     types.Filter
	fetchLiveUsers      []*models.User
	notifications       []*notifications.Notification
	nextNotification    *types.MatchListCursor
	referralReferrerID  uuid.UUID
	referralReferredID  uuid.UUID
	referralReward      decimal.Decimal
	referralErr         error
	reportUserPublicID  int64
	reportKind          string
	reportDescription   string
	reportAuthUser      *models.User
	reportErr           error
}

type upsertPreferenceCall struct {
	userID           uuid.UUID
	preferenceItemID string
	enabled          bool
}

func (r *fakeUserRepository) ExistsByNameOrMail(input string) (bool, error) {
	r.checkedNameOrMail = input
	return r.exists, r.existsErr
}

func (r *fakeUserRepository) ExistsByUsername(username string) (bool, error) {
	r.checkedUsername = username
	return r.usernameExists, r.usernameExistsErr
}

func (r *fakeUserRepository) ExistsByEmail(email string) (bool, error) {
	r.checkedEmail = email
	return r.emailExists, r.emailExistsErr
}

func (r *fakeUserRepository) Create(user *models.User) error {
	if r.createErr != nil {
		return r.createErr
	}
	r.created = user
	if r.byID == nil {
		r.byID = make(map[uuid.UUID]*models.User)
	}
	r.byID[user.ID] = user
	return nil
}

func (r *fakeUserRepository) CreateRegisteredUser(ctx context.Context, user *models.User, referral *domainuser.Referral) error {
	if referral != nil {
		if _, err := r.AddReferral(ctx, referral.ReferrerID(), referral.ReferredID(), referral.RewardAmount()); err != nil {
			return err
		}
	}
	return r.Create(user)
}

func (r *fakeUserRepository) GetByID(userID uuid.UUID) (*models.User, error) {
	if user, ok := r.byID[userID]; ok {
		return user, nil
	}
	return nil, errors.New("user not found")
}

func (r *fakeUserRepository) GetByUserNameOrEmailOrUsername(input string) (*models.User, error) {
	if r.byUsernameErr != nil {
		return nil, r.byUsernameErr
	}
	if r.byUsername == nil {
		return nil, errors.New("user not found")
	}
	return r.byUsername, nil
}

func (r *fakeUserRepository) GetByNameOrMailWithoutRelations(input string) (*models.User, error) {
	if r.byNameOrMailErr != nil {
		return nil, r.byNameOrMailErr
	}
	if r.byNameOrMail != nil {
		return r.byNameOrMail, nil
	}
	return nil, errors.New("user not found")
}

func (r *fakeUserRepository) GetUserByPublicIdWithoutRelations(filters types.Filter) (*models.User, error) {
	if r.byPublicIDErr != nil {
		return nil, r.byPublicIDErr
	}
	if user, ok := r.byPublicID[filters.UserID]; ok {
		return user, nil
	}
	return nil, ports.ErrNotFound
}

func (r *fakeUserRepository) GetUserByUUIDdWithoutRelations(filters types.Filter) (*models.User, error) {
	if r.byUUIDErr != nil {
		return nil, r.byUUIDErr
	}
	if user, ok := r.byUUID[filters.UserUUID]; ok {
		return user, nil
	}
	return nil, ports.ErrNotFound
}

func (r *fakeUserRepository) GetUserUUIDByPublicID(ctx context.Context, publicID int64) (uuid.UUID, error) {
	if id, ok := r.userUUIDByPublicID[publicID]; ok {
		return id, nil
	}
	return uuid.Nil, errors.New("user not found")
}

func (r *fakeUserRepository) Report(ctx context.Context, userPublicID int64, kind string, description string, authUser *models.User) error {
	r.reportUserPublicID = userPublicID
	r.reportKind = kind
	r.reportDescription = description
	r.reportAuthUser = authUser
	return r.reportErr
}

func (r *fakeUserRepository) UpdateUser(user *models.User) error {
	r.updated = user
	if r.byID == nil {
		r.byID = make(map[uuid.UUID]*models.User)
	}
	r.byID[user.ID] = user
	return r.updateErr
}

func (r *fakeUserRepository) UpdateUserProfile(_ context.Context, update ports.UserProfileUpdate) error {
	copyUpdate := update
	r.profileUpdate = &copyUpdate
	if r.profileUpdateErr != nil {
		return r.profileUpdateErr
	}

	user, ok := r.byUUID[update.UserID]
	if !ok {
		return errors.New("user not found")
	}
	if update.UserName != nil {
		user.UserName = *update.UserName
	}
	if update.DisplayName != nil {
		user.DisplayName = *update.DisplayName
	}
	if update.Email != nil {
		user.Email = *update.Email
	}
	if update.PasswordHash != nil {
		user.Password = *update.PasswordHash
	}
	if update.Website != nil {
		user.Website = *update.Website
	}
	if update.Bio != nil {
		bio := utils.LocalizedString(update.Bio)
		user.Bio = &bio
	}
	if update.DateOfBirth != nil {
		user.DateOfBirth = update.DateOfBirth
	}
	if update.PrivacyLevel != nil {
		user.PrivacyLevel = constants.PrivacyLevel(*update.PrivacyLevel)
	}
	if update.Location != nil {
		location := update.Location
		r.upsertLocation = &utils.Location{
			ContentableType: utils.LocationOwnerUser,
			ContentableID:   update.UserID,
			CountryCode:     &location.CountryCode,
			Address:         &location.Address,
			City:            &location.City,
			Country:         &location.Country,
			Region:          &location.Region,
			Timezone:        &location.Timezone,
			Display:         &location.Display,
			Latitude:        &location.Latitude,
			Longitude:       &location.Longitude,
			LocationPoint:   utils.NewLocationPoint(location.Latitude, location.Longitude),
		}
		user.Location = r.upsertLocation
	}

	r.updated = user
	if r.byID == nil {
		r.byID = make(map[uuid.UUID]*models.User)
	}
	r.byID[user.ID] = user
	return nil
}

func (r *fakeUserRepository) DeleteUser(filters types.Filter) error {
	r.deletedFilter = filters
	return nil
}

func (r *fakeUserRepository) UpsertLocation(location *utils.Location) error {
	r.upsertLocation = location
	return nil
}

func (r *fakeUserRepository) UpsertUserPreference(ctx context.Context, userID uuid.UUID, preferenceItemID string, enabled bool) error {
	r.upsertPreference = &upsertPreferenceCall{
		userID: userID, preferenceItemID: preferenceItemID, enabled: enabled,
	}
	return nil
}

func (r *fakeUserRepository) FetchNearbyUsers(filters types.Filter) ([]types.NearbyUser, *float64, error) {
	r.fetchNearbyFilter = filters
	return r.fetchNearbyUsers, r.fetchNearbyDistance, nil
}

func (r *fakeUserRepository) FetchLiveUsers(filters types.Filter) ([]*models.User, error) {
	r.fetchLiveFilter = filters
	return r.fetchLiveUsers, nil
}

func (r *fakeUserRepository) GetUsersStartingWith(letter string, limit int) ([]models.User, error) {
	return r.usersStartingWith, nil
}

func (r *fakeUserRepository) FetchUserNotifications(ctx context.Context, authUser *models.User, cursor *types.MatchListCursor, limit int) ([]*notifications.Notification, *types.MatchListCursor, error) {
	return r.notifications, r.nextNotification, nil
}

func (r *fakeUserRepository) GetPreferences() (*models.PreferencesData, error) {
	return &models.PreferencesData{}, nil
}

func (r *fakeUserRepository) AddReferral(ctx context.Context, referrerID uuid.UUID, referredUserID uuid.UUID, rewardAmount decimal.Decimal) (*decimal.Decimal, error) {
	r.referralReferrerID = referrerID
	r.referralReferredID = referredUserID
	r.referralReward = rewardAmount
	if r.referralErr != nil {
		return nil, r.referralErr
	}
	balance := decimal.NewFromInt(1)
	return &balance, nil
}

type fakeEngagementRepository struct {
	ports.EngagementRepository
	engagements []models.EngagementDetail

	toggles []engagementToggle
	has     map[models.EngagementKind]bool

	reciprocalCalls    []reciprocalInteractionCall
	reciprocalStates   map[domainuser.EngagementKind]bool
	reciprocalErr      error
	reciprocalNewMatch bool

	recordedViews    []engagementToggle
	recordViewResult bool
	recordViewErr    error
}

type reciprocalInteractionCall struct {
	actorID  uuid.UUID
	targetID uuid.UUID
	intent   domainuser.InteractionStateIntent
}

type engagementToggle struct {
	engagerID       uuid.UUID
	engageeID       uuid.UUID
	kind            models.EngagementKind
	contentableID   uuid.UUID
	contentableType models.EngagementContentableType
}

func (r *fakeEngagementRepository) ApplyReciprocalUserInteraction(ctx context.Context, actorID uuid.UUID, targetID uuid.UUID, intent domainuser.InteractionStateIntent) (domainuser.InteractionStateTransition, error) {
	r.reciprocalCalls = append(r.reciprocalCalls, reciprocalInteractionCall{
		actorID:  actorID,
		targetID: targetID,
		intent:   intent,
	})
	if r.reciprocalErr != nil {
		return domainuser.InteractionStateTransition{}, r.reciprocalErr
	}
	pair, err := intent.EngagementPair()
	if err != nil {
		return domainuser.InteractionStateTransition{}, err
	}
	if r.reciprocalStates == nil {
		r.reciprocalStates = make(map[domainuser.EngagementKind]bool)
	}
	transition, err := intent.Transition(r.reciprocalStates[pair.Given])
	if err != nil {
		return domainuser.InteractionStateTransition{}, err
	}
	r.reciprocalStates[pair.Given] = transition.Enabled
	transition.NewMatch = r.reciprocalNewMatch
	return transition, nil
}

func (r *fakeEngagementRepository) ToggleEngagement(ctx context.Context, engagerID uuid.UUID, engageeID uuid.UUID, kind models.EngagementKind, contentableID uuid.UUID, contentableType models.EngagementContentableType) (bool, error) {
	r.toggles = append(r.toggles, engagementToggle{
		engagerID: engagerID, engageeID: engageeID, kind: kind, contentableID: contentableID, contentableType: contentableType,
	})
	return true, nil
}

func (r *fakeEngagementRepository) RecordViewOnce(ctx context.Context, engagerID uuid.UUID, engageeID uuid.UUID, kind models.EngagementKind, contentableID uuid.UUID, contentableType models.EngagementContentableType) (bool, error) {
	r.recordedViews = append(r.recordedViews, engagementToggle{
		engagerID: engagerID, engageeID: engageeID, kind: kind, contentableID: contentableID, contentableType: contentableType,
	})
	return r.recordViewResult, r.recordViewErr
}

func (r *fakeEngagementRepository) HasUserEngaged(ctx context.Context, engagerID uuid.UUID, engageeID uuid.UUID, kind models.EngagementKind) (bool, error) {
	if r.has == nil {
		return false, nil
	}
	return r.has[kind], nil
}

func (r *fakeEngagementRepository) GetEngagements(ctx context.Context, contentableType models.EngagementContentableType, contentableID uuid.UUID, engagementKind models.EngagementKind, cursor *types.MatchListCursor, limit int, viewers ...uuid.UUID) ([]models.EngagementDetail, *types.MatchListCursor, error) {
	return r.engagements, nil, nil
}

type fakeNotificationRepository struct {
	ports.NotificationRepository
	sent       []string
	recipients []int64
}

func (r *fakeNotificationRepository) SendNotificationToUser(ctx context.Context, sender models.User, receiver models.User, notificationType string, notificationTitle string, notificationMessage string, payload notifications.NotificationPayload) error {
	r.sent = append(r.sent, notificationType)
	r.recipients = append(r.recipients, receiver.PublicID)
	return nil
}

type fakePostRepository struct {
	ports.PostRepository

	createContentableType string
	createValues          map[string][]string
	createFiles           []*domainmedia.UploadedFile
	createAuthor          *models.User
	createdPostID         uuid.UUID
	getPostByID           *types.PublicPost
	getPostBySlugFilter   types.Filter
	getPostBySlug         *types.PublicPost
	getPostByPublicID     *types.PublicPost
	getPostByPublicIDArg  int64
	timelineFilter        types.Filter
	userPostsUserID       uuid.UUID
	userPostsFilter       types.Filter
	userPosts             []types.PublicPost
	userRepliesFilter     types.Filter
	userReplies           []types.PublicPost
	userMediasFilter      types.Filter
	userMedias            []types.PublicPostMediaWithUser
	userMediasCursor      *int64
	recentHashtagsFilter  types.Filter
	recentHashtags        []types.HashtagStats
	timeline              types.PublicPostPage
	timelineVibesFilter   types.Filter
	timelineVibes         types.PublicPostPage
	searchFilter          types.Filter
	search                types.PublicPostPage
	voteChoiceID          uuid.UUID
	voteWeight            int
	voteRank              int
	voteUserID            uuid.UUID
	eventRSVPPostID       int64
	eventRSVPUserID       uuid.UUID
	eventRSVPStatus       *postpayloads.EventAttendanceStatus
	eventRSVPResult       *postpayloads.EventRSVPResult
	eventRSVPErr          error
	likeFilter            types.Filter
	dislikeFilter         types.Filter
	bananaFilter          types.Filter
	deleteFilter          types.Filter
	reportPostID          int64
	reportKind            string
	reportDescription     string
	reportAuthUser        *models.User
	bookmarkFilter        types.Filter
	viewFilter            types.Filter
	viewResult            bool
	viewErr               error
	tipPostID             int64
	tipAuthUser           *models.User
	tipAmount             decimal.Decimal
	tipIdempotencyKey     domainwallet.IdempotencyKey
	tipBalance            decimal.Decimal
	pillarsFilter         types.Filter
	pillars               []taxonomy.Pillar
}

func (r *fakePostRepository) CreateContentablePost(ctx context.Context, values map[string][]string, files []*domainmedia.UploadedFile, author *models.User, contentableType string, contentableID *uuid.UUID) (*post.Post, error) {
	r.createContentableType = contentableType
	r.createValues, r.createFiles = values, files
	r.createAuthor = author
	if r.createdPostID == uuid.Nil {
		r.createdPostID = uuid.New()
	}
	return &post.Post{ID: r.createdPostID, PostKind: post.PostKind(contentableType)}, nil
}

func (r *fakePostRepository) FindPublicPostByID(id uuid.UUID, viewer *types.Actor) (*types.PublicPost, error) {
	if r.getPostByID != nil {
		return r.getPostByID, nil
	}
	kind := post.PostKindPost
	if r.createContentableType != "" {
		kind = post.PostKind(r.createContentableType)
	}
	return &types.PublicPost{PostKind: string(kind)}, nil
}

func (r *fakePostRepository) FindPublicPostByIDIncludingUnpublished(id uuid.UUID) (*types.PublicPost, error) {
	return r.FindPublicPostByID(id, nil)
}

func (r *fakePostRepository) FindPublicPostBySlug(filters types.Filter) (*types.PublicPost, error) {
	r.getPostBySlugFilter = filters
	if r.getPostBySlug != nil {
		return r.getPostBySlug, nil
	}
	return &types.PublicPost{Slug: filters.Slug}, nil
}

func (r *fakePostRepository) FindPublicPostByPublicID(id int64, viewer *types.Actor) (*types.PublicPost, error) {
	r.getPostByPublicIDArg = id
	if r.getPostByPublicID != nil {
		return r.getPostByPublicID, nil
	}
	return &types.PublicPost{ID: types.SnowflakeID(id), PublicID: types.SnowflakeID(id)}, nil
}

func (r *fakePostRepository) FetchPublicTimeline(filters types.Filter) (types.PublicPostPage, error) {
	r.timelineFilter = filters
	return r.timeline, nil
}

func (r *fakePostRepository) SearchPublicPosts(filters types.Filter) (types.PublicPostPage, error) {
	r.searchFilter = filters
	return r.search, nil
}

func (r *fakePostRepository) FetchPublicUserPosts(userID uuid.UUID, filters types.Filter) ([]types.PublicPost, error) {
	r.userPostsUserID = userID
	r.userPostsFilter = filters
	return r.userPosts, nil
}

func (r *fakePostRepository) FetchPublicUserPostReplies(filters types.Filter) ([]types.PublicPost, error) {
	r.userRepliesFilter = filters
	return r.userReplies, nil
}

func (r *fakePostRepository) FetchPublicUserMedia(filters types.Filter) (types.PublicPostMediaPage, error) {
	r.userMediasFilter = filters
	return types.PublicPostMediaPage{Items: r.userMedias, NextPublicID: r.userMediasCursor}, nil
}

func (r *fakePostRepository) GetRecentHashtags(filters types.Filter) ([]types.HashtagStats, error) {
	r.recentHashtagsFilter = filters
	return r.recentHashtags, nil
}

func (r *fakePostRepository) FetchPublicTimelineVibes(filters types.Filter) (types.PublicPostPage, error) {
	r.timelineVibesFilter = filters
	return r.timelineVibes, nil
}

func (r *fakePostRepository) Vote(ctx context.Context, choiceID uuid.UUID, weight int, rank int, userID uuid.UUID) error {
	r.voteChoiceID = choiceID
	r.voteWeight = weight
	r.voteRank = rank
	r.voteUserID = userID
	return nil
}

func (r *fakePostRepository) Like(filters types.Filter) error {
	r.likeFilter = filters
	return nil
}

func (r *fakePostRepository) Dislike(filters types.Filter) error {
	r.dislikeFilter = filters
	return nil
}

func (r *fakePostRepository) Banana(filters types.Filter) error {
	r.bananaFilter = filters
	return nil
}

func (r *fakePostRepository) Delete(filters types.Filter) error {
	r.deleteFilter = filters
	return nil
}

func (r *fakePostRepository) Report(ctx context.Context, postID int64, kind string, description string, authUser *models.User) error {
	r.reportPostID = postID
	r.reportKind = kind
	r.reportDescription = description
	r.reportAuthUser = authUser
	return nil
}

func (r *fakePostRepository) Bookmark(filters types.Filter) error {
	r.bookmarkFilter = filters
	return nil
}

func (r *fakePostRepository) View(filters types.Filter) (bool, error) {
	r.viewFilter = filters
	return r.viewResult, r.viewErr
}

func (r *fakePostRepository) SetEventRSVP(ctx context.Context, postPublicID int64, userID uuid.UUID, status *postpayloads.EventAttendanceStatus) (*postpayloads.EventRSVPResult, error) {
	r.eventRSVPPostID = postPublicID
	r.eventRSVPUserID = userID
	r.eventRSVPStatus = status
	if r.eventRSVPResult == nil {
		r.eventRSVPResult = &postpayloads.EventRSVPResult{Status: status}
	}
	return r.eventRSVPResult, r.eventRSVPErr
}

func (r *fakePostRepository) Tip(ctx context.Context, postID int64, authUser *models.User, amount decimal.Decimal, idempotencyKey domainwallet.IdempotencyKey) (*decimal.Decimal, error) {
	r.tipPostID = postID
	r.tipAuthUser = authUser
	r.tipAmount = amount
	r.tipIdempotencyKey = idempotencyKey
	if r.tipBalance.IsZero() {
		r.tipBalance = decimal.NewFromInt(10)
	}
	return &r.tipBalance, nil
}

func (r *fakePostRepository) GetPillarsWithClusters(filters types.Filter) ([]taxonomy.Pillar, error) {
	r.pillarsFilter = filters
	return r.pillars, nil
}

func (r *fakePostRepository) FetchPublicPostsByKind(filters types.Filter) (types.PublicPostPage, error) {
	return types.PublicPostPage{Posts: []types.PublicPost{{PostKind: string(filters.PostKind)}}}, nil
}

type fakeChatRepository struct {
	ports.ChatRepository

	privateChat        *chat.Chat
	privateChatErr     error
	privateFrom        uuid.UUID
	privateTo          uuid.UUID
	createdPrivate     *chat.Chat
	chatsByUserID      []chat.Chat
	chatsByUserIDArg   uuid.UUID
	chatListQuery      ports.ChatListQuery
	chatListHasMore    bool
	message            *post.Post
	messagesByChatID   []post.Post
	messageUserID      uuid.UUID
	messageChatID      uuid.UUID
	messageListQuery   ports.ChatMessageListQuery
	messageListHasMore bool
	typingChatID       uuid.UUID
	typingUserID       uuid.UUID
	typingValue        bool
	action             string
	actionAuthUser     *models.User
	actionChatID       uuid.UUID
	actionUserID       uuid.UUID
	actionMessageID    uuid.UUID
	markedReadChatID   uuid.UUID
	markedReadMessages []uuid.UUID
	expiredMessages    []chat.ExpiredMessage
	expireNow          time.Time
	expireLimit        int
	expireErr          error
	openResult         *chat.OpenMessageResult
	openErr            error
	openAuthUser       *models.User
	openChatID         uuid.UUID
	openMessageID      uuid.UUID
	openNow            time.Time
}

func (r *fakeChatRepository) SendTypingEvent(chatID, userID uuid.UUID, typing bool) error {
	r.typingChatID = chatID
	r.typingUserID = userID
	r.typingValue = typing
	return nil
}

func (r *fakeChatRepository) GetPrivateChatBetweenUsers(fromUser, toUser uuid.UUID) (*chat.Chat, error) {
	r.privateFrom = fromUser
	r.privateTo = toUser
	if r.privateChatErr != nil {
		return nil, r.privateChatErr
	}
	if r.privateChat != nil {
		return r.privateChat, nil
	}
	return nil, chat.ErrChatNotFound
}

func (r *fakeChatRepository) CreatePrivateChat(fromUser, toUser uuid.UUID) (*chat.Chat, error) {
	r.createdPrivate = &chat.Chat{ID: uuid.New(), CreatorID: fromUser}
	return r.createdPrivate, nil
}

func (r *fakeChatRepository) ListChats(_ context.Context, query ports.ChatListQuery) (ports.ChatListPage, error) {
	r.chatsByUserIDArg = query.UserID
	r.chatListQuery = query
	return ports.ChatListPage{Chats: r.chatsByUserID, HasMore: r.chatListHasMore}, nil
}

func (r *fakeChatRepository) AddMessageToChat(ctx context.Context, values map[string][]string, files []*domainmedia.UploadedFile, author *models.User) (*post.Post, error) {
	if r.message != nil {
		return r.message, nil
	}
	chatID := uuid.New()
	return &post.Post{ID: uuid.New(), AuthorID: author.ID, ContentableID: &chatID}, nil
}

func (r *fakeChatRepository) ListChatMessages(_ context.Context, query ports.ChatMessageListQuery) (ports.ChatMessageListPage, error) {
	r.messageUserID = query.UserID
	r.messageChatID = query.ChatID
	r.messageListQuery = query
	return ports.ChatMessageListPage{Messages: r.messagesByChatID, HasMore: r.messageListHasMore}, nil
}

func (r *fakeChatRepository) PinMessage(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	r.recordChatAction("pin", authUser, chatID, userID, messageID)
	return nil
}

func (r *fakeChatRepository) UnpinMessage(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	r.recordChatAction("unpin", authUser, chatID, userID, messageID)
	return nil
}

func (r *fakeChatRepository) DeleteMessageForUser(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	r.recordChatAction("delete_message_for_user", authUser, chatID, userID, messageID)
	return nil
}

func (r *fakeChatRepository) DeleteMessageForAll(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	r.recordChatAction("delete_message_for_all", authUser, chatID, userID, messageID)
	return nil
}

func (r *fakeChatRepository) DeleteChatForUser(ctx context.Context, authUser *models.User, chatID, userID uuid.UUID) error {
	r.recordChatAction("delete_chat_for_user", authUser, chatID, userID, uuid.Nil)
	return nil
}

func (r *fakeChatRepository) DeleteChatForAll(ctx context.Context, authUser *models.User, chatID uuid.UUID) error {
	r.recordChatAction("delete_chat_for_all", authUser, chatID, uuid.Nil, uuid.Nil)
	return nil
}

func (r *fakeChatRepository) DeleteChat(ctx context.Context, authUser *models.User, chatID, userID uuid.UUID) error {
	r.recordChatAction("delete_chat", authUser, chatID, userID, uuid.Nil)
	return nil
}

func (r *fakeChatRepository) DeleteMessage(ctx context.Context, authUser *models.User, chatID, userID, messageID uuid.UUID) error {
	r.recordChatAction("delete_message", authUser, chatID, userID, messageID)
	return nil
}

func (r *fakeChatRepository) DeleteChatHistoryForUser(ctx context.Context, authUser *models.User, chatID uuid.UUID) error {
	r.recordChatAction("delete_history_for_user", authUser, chatID, uuid.Nil, uuid.Nil)
	return nil
}

func (r *fakeChatRepository) DeleteChatHistoryForAll(ctx context.Context, authUser *models.User, chatID uuid.UUID) error {
	r.recordChatAction("delete_history_for_all", authUser, chatID, uuid.Nil, uuid.Nil)
	return nil
}

func (r *fakeChatRepository) MarkChatMessageRead(ctx context.Context, authUser *models.User, chatID uuid.UUID, messages []uuid.UUID) error {
	r.markedReadChatID = chatID
	r.markedReadMessages = messages
	return nil
}

func (r *fakeChatRepository) ExpireMessages(_ context.Context, now time.Time, limit int) ([]chat.ExpiredMessage, error) {
	r.expireNow = now
	r.expireLimit = limit
	return r.expiredMessages, r.expireErr
}

func (r *fakeChatRepository) OpenMessage(_ context.Context, authUser *models.User, chatID, messageID uuid.UUID, now time.Time) (*chat.OpenMessageResult, error) {
	r.openAuthUser = authUser
	r.openChatID = chatID
	r.openMessageID = messageID
	r.openNow = now
	return r.openResult, r.openErr
}

func (r *fakeChatRepository) recordChatAction(action string, authUser *models.User, chatID, userID, messageID uuid.UUID) {
	r.action = action
	r.actionAuthUser = authUser
	r.actionChatID = chatID
	r.actionUserID = userID
	r.actionMessageID = messageID
}

type fakeRealtimeNotifier struct {
	room  string
	event string
	msg   string
	err   error
}

func (r *fakeRealtimeNotifier) BroadcastToRoom(namespace string, room string, event string, msg string) error {
	r.room = room
	r.event = event
	r.msg = msg
	return r.err
}

type fakeMediaRepository struct {
	ports.MediaRepository
}

func (r *fakeMediaRepository) AddMedia(ownerID uuid.UUID, ownerType media.OwnerType, userID uuid.UUID, role media.MediaRole, file *domainmedia.UploadedFile) (*media.Media, error) {
	return &media.Media{ID: uuid.New(), OwnerID: ownerID, OwnerType: ownerType, UserID: userID, Role: role}, nil
}

type fakeMatchesRepository struct {
	ports.MatchesRepository
}
