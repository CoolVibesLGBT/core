package bootstrap

import (
	"core/adapters/inbound/http/routes"
	"core/adapters/inbound/mcpserver"
	usecases "core/application/usecases"
	"core/helpers"
	"core/infrastructure/ai"
	"core/infrastructure/auth"
	"core/infrastructure/billing"
	telegramService "core/infrastructure/bot/telegram"
	infraBroadcast "core/infrastructure/broadcast"
	"core/infrastructure/db"
	"core/infrastructure/geoip"
	"core/infrastructure/identity"
	infraMedia "core/infrastructure/media"
	"core/infrastructure/repositories"
	"core/infrastructure/socket"
	"core/infrastructure/storage"
	"core/mcp"
	broadcastworker "core/workers/broadcast"
	newsworker "core/workers/news"
	"errors"
	"os"
)

func InitializeApp() (*App, error) {
	if err := storage.ValidateConfiguration(); err != nil {
		return nil, err
	}
	if err := helpers.ValidateUserJWTConfiguration(); err != nil {
		return nil, err
	}
	captcha, err := registrationCaptchaFromEnvironment()
	if err != nil {
		return nil, err
	}
	gormDB, err := db.NewDatabase()
	if err != nil {
		return nil, err
	}
	initialized := false
	defer func() {
		if !initialized {
			_ = db.Close(gormDB)
		}
	}()
	node, err := helpers.NewDefaultNode()
	if err != nil {
		return nil, err
	}
	config := ai.NewConfig()
	client := ai.NewHTTPClient()
	registry, err := ai.NewRegistry(config, client)
	if err != nil {
		return nil, err
	}

	aiService := usecases.NewAIService(registry)
	reader, err := geoip.Open()
	if err != nil {
		return nil, err
	}
	defer func() {
		if !initialized {
			_ = reader.Close()
		}
	}()

	engagementRepository := repositories.NewEngagementRepository(gormDB)
	notificationRepository := repositories.NewNotificationRepository(gormDB, node)
	gateway, err := premiumGatewayFromEnvironment()
	if err != nil {
		return nil, err
	}
	userRepository := repositories.NewUserRepository(gormDB, reader, node, engagementRepository, notificationRepository, repositories.WithPremiumGateway(gateway))
	mediaRepository := repositories.NewMediaRepository(gormDB, node)
	privatePhotoRepository := repositories.NewPrivatePhotoRepository(gormDB, node, mediaRepository)
	postRepository := repositories.NewPostRepository(gormDB, node, mediaRepository, userRepository, notificationRepository)
	placeRepository := repositories.NewPlaceRepository(gormDB, node, mediaRepository, userRepository, notificationRepository, postRepository)
	newsRepository := repositories.NewNewsRepository(gormDB, node, mediaRepository, userRepository, notificationRepository, postRepository)
	newsService := usecases.NewNewsService(userRepository, postRepository, mediaRepository, placeRepository, newsRepository)
	placeService := usecases.NewPlaceService(userRepository, postRepository, mediaRepository, placeRepository)
	mcpServer, err := mcpserver.NewServer(aiService, newsService, placeService)
	if err != nil {
		return nil, err
	}

	publicIDGenerator := identity.NewSnowflakePublicIDGenerator(node)
	tokenDecoder := auth.TokenDecoder{}
	socketService := socket.NewSocketService(gormDB)
	notificationRepository.SetInboxPublisher(socketService.PublishInboxChange)
	userService := usecases.NewUserService(
		userRepository,
		postRepository,
		mediaRepository,
		engagementRepository,
		notificationRepository,
		usecases.WithRegistrationCaptcha(captcha.Enabled, auth.NewGoogleCaptchaVerifier(os.Getenv("CAPTCHA_SECRET_KEY"), nil)),
		usecases.WithPasswordHasher(auth.PasswordHasher{}),
		usecases.WithTokenIssuer(auth.TokenIssuer{}),
		usecases.WithPublicIDGenerator(publicIDGenerator),
		usecases.WithRemoteImageFetcher(infraMedia.NewRemoteImageFetcher(nil)),
		usecases.WithPrivatePhotoBlockRevoker(privatePhotoRepository),
		usecases.WithPrivatePhotoRealtimePublisher(socketService),
	)
	postService := usecases.NewPostService(userRepository, postRepository, mediaRepository, socketService)
	listingRepository := repositories.NewListingRepository(gormDB, node, mediaRepository, userRepository, notificationRepository, postRepository)
	classifiedService := usecases.NewClassifiedService(userRepository, postRepository, mediaRepository, placeRepository, listingRepository)
	matchesRepository := repositories.NewMatchesRepository(gormDB, notificationRepository)
	matchesService := usecases.NewMatchService(userRepository, matchesRepository)
	friendshipService := usecases.NewFriendshipService(repositories.NewFriendshipRepository(gormDB, node))
	chatRepository := repositories.NewChatRepository(gormDB, node, postRepository, userRepository, notificationRepository)
	chatService := usecases.NewChatService(socketService, userRepository, postRepository, mediaRepository, matchesRepository, chatRepository, notificationRepository)
	notificationsService := usecases.NewNotificationsService(notificationRepository)
	privatePhotoService := usecases.NewPrivatePhotoService(
		privatePhotoRepository,
		notificationRepository,
		socketService,
		usecases.WithPremiumUnlimitedPrivatePhotos(featureFlagEnabled("FF_PREMIUM_UNLIMITED_PRIVATE_PHOTOS", true)),
	)
	paymentRepository := repositories.NewPaymentRepository(gormDB, node, mediaRepository, userRepository, notificationRepository)
	paymentService := usecases.NewPaymentService(paymentRepository, userRepository, postRepository, mediaRepository).WithPremiumGateway(gateway)
	paymentRepository.SetWalletPublisher(socketService.PublishWalletChange)
	gatewayEvents := usecases.NewGatewayEventService(paymentRepository, os.Getenv("KEWL_WEBHOOK_SECRET"))
	var reconciler *repositories.WalletReconciler
	if deposits := billing.NewKewlFromEnv(); deposits != nil {
		reconciler = &repositories.WalletReconciler{Store: paymentRepository, Source: deposits, Deposits: true}
		paymentService.WithDeposits(deposits, paymentRepository)
		gatewayEvents.WithCheckoutVerification(deposits.VerifyCheckout)
	}
	if payouts := billing.NewKewlPayoutFromEnv(); payouts != nil {
		guard, guardErr := repositories.WalletGuardFromEnv()
		if guardErr != nil {
			return nil, guardErr
		}
		if reconciler == nil {
			reconciler = &repositories.WalletReconciler{Store: paymentRepository, Source: payouts}
		}
		reconciler.Payouts = true
		gatewayEvents.WithCheckoutVerification(payouts.VerifyCheckout)
		paymentRepository.SetWalletGuard(guard)
		paymentService.WithWithdrawals(payouts, paymentRepository)
	}
	sitemapRepository := repositories.NewSitemapRepository(gormDB)
	sitemapService := usecases.NewSitemapService(sitemapRepository)
	sessionService := usecases.NewSessionService(userRepository, tokenDecoder, socketService)
	mediaAccessService := usecases.NewMediaAccessService(mediaRepository, privatePhotoRepository)
	systemRepository := repositories.NewSystemRepository(gormDB)
	systemService := usecases.NewSystemServiceWithCaptcha(systemRepository, captcha)
	moderationRepository := repositories.NewModerationRepository(gormDB)
	moderationService := usecases.NewModerationService(moderationRepository)
	broadcastGateway := infraBroadcast.NewGateway(broadcastGatewayConfigFromEnvironment(), nil)
	broadcastService := usecases.NewBroadcastService(broadcastGateway)
	telegramRuntime, err := telegramService.New()
	if err != nil {
		helpers.Error("Telegram disabled: %v", err)
		telegramRuntime = nil
	}
	newsWorkerDependencies := newsworker.Dependencies{
		Users: userService,
		News:  newsService,
	}
	if telegramRuntime != nil {
		newsWorkerDependencies.Notifier = telegramRuntime
	}
	router := routes.NewRouter(routes.Dependencies{
		MCPServer:             mcpServer,
		UserService:           userService,
		PostService:           postService,
		PlaceService:          placeService,
		NewsService:           newsService,
		ClassifiedService:     classifiedService,
		MatchesService:        matchesService,
		FriendshipService:     friendshipService,
		ChatService:           chatService,
		NotificationService:   notificationsService,
		PaymentService:        paymentService,
		GatewayEventService:   gatewayEvents,
		SystemService:         systemService,
		ModerationService:     moderationService,
		BroadcastService:      broadcastService,
		BroadcastGiftService:  usecases.NewBroadcastGiftService(repositories.NewBroadcastGiftRepository(gormDB)),
		ReferralRewardService: usecases.NewReferralRewardService(repositories.NewReferralRewardRepository(gormDB)),
		PrivatePhotoService:   privatePhotoService,
		SessionService:        sessionService,
		SitemapService:        sitemapService,
		MediaAccessService:    mediaAccessService,
		RemoteMediaReader:     storage.Reader{},
		TokenDecoder:          sessionService,
		TelegramProcessor:     telegramRuntime,
	})

	application := &App{
		WalletReconciler:         reconciler,
		PaymentService:           paymentService,
		DB:                       gormDB,
		Router:                   router,
		MCPServer:                mcpServer,
		SnowFlakeNode:            node,
		AIRegistry:               registry,
		GEOIPDB:                  reader,
		UserService:              userService,
		NewsService:              newsService,
		ChatService:              chatService,
		BroadcastService:         broadcastService,
		TelegramService:          telegramRuntime,
		NotificationRepository:   notificationRepository,
		MediaProcessorRepository: mediaRepository,
		MediaProcessingObserver:  privatePhotoService,
		NewsWorkerDependencies:   newsWorkerDependencies,
		BroadcastWorkerDependencies: broadcastworker.Dependencies{
			Repository: userRepository,
			Users:      userService,
			Gateway:    broadcastGateway,
		},
	}
	initialized = true
	return application, nil
}

func InitializeMCPOnly() (*mcp.MCPServer, error) {
	server, _, err := InitializeMCPOnlyWithCleanup()
	return server, err
}

func InitializeMCPOnlyWithCleanup() (*mcp.MCPServer, func() error, error) {
	if err := storage.ValidateConfiguration(); err != nil {
		return nil, nil, err
	}
	config := ai.NewConfig()
	client := ai.NewHTTPClient()
	registry, err := ai.NewRegistry(config, client)
	if err != nil {
		return nil, nil, err
	}
	aiService := usecases.NewAIService(registry)
	gormDB, err := db.NewDatabase()
	if err != nil {
		return nil, nil, err
	}
	initialized := false
	defer func() {
		if !initialized {
			_ = db.Close(gormDB)
		}
	}()
	reader, err := geoip.Open()
	if err != nil {
		return nil, nil, err
	}
	defer func() {
		if !initialized {
			_ = reader.Close()
		}
	}()
	node, err := helpers.NewDefaultNode()
	if err != nil {
		return nil, nil, err
	}
	engagementRepository := repositories.NewEngagementRepository(gormDB)
	notificationRepository := repositories.NewNotificationRepository(gormDB, node)
	userRepository := repositories.NewUserRepository(gormDB, reader, node, engagementRepository, notificationRepository)
	mediaRepository := repositories.NewMediaRepository(gormDB, node)
	postRepository := repositories.NewPostRepository(gormDB, node, mediaRepository, userRepository, notificationRepository)
	placeRepository := repositories.NewPlaceRepository(gormDB, node, mediaRepository, userRepository, notificationRepository, postRepository)
	newsRepository := repositories.NewNewsRepository(gormDB, node, mediaRepository, userRepository, notificationRepository, postRepository)
	newsService := usecases.NewNewsService(userRepository, postRepository, mediaRepository, placeRepository, newsRepository)
	placeService := usecases.NewPlaceService(userRepository, postRepository, mediaRepository, placeRepository)
	server, err := mcpserver.NewServer(aiService, newsService, placeService)
	if err != nil {
		return nil, nil, err
	}
	initialized = true
	cleanup := func() error {
		return errors.Join(reader.Close(), db.Close(gormDB))
	}
	return server, cleanup, nil
}
