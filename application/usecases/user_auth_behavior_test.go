package usecases

import (
	"context"
	"core/application/ports"
	"core/constants"
	domainuser "core/domain/user"
	"core/models"
	"errors"
	"testing"

	"github.com/google/uuid"
)

func TestRegisterUserCreatesUserAndReturnsIssuedToken(t *testing.T) {
	userRepo := &fakeUserRepository{byID: map[uuid.UUID]*models.User{}}
	captcha := &fakeCaptchaVerifier{valid: true}
	events := &fakeEventPublisher{}
	tokenIssuer := &fakeTokenIssuer{token: "issued-token"}
	service := NewUserService(
		userRepo,
		&fakePostRepository{},
		&fakeMediaRepository{},
		&fakeEngagementRepository{},
		&fakeNotificationRepository{},
		WithCaptchaVerifier(captcha),
		WithPasswordHasher(&fakePasswordHasher{}),
		WithTokenIssuer(tokenIssuer),
		WithPublicIDGenerator(&fakePublicIDGenerator{next: 4242}),
		WithEventPublisher(events),
	)

	user, token, err := service.RegisterUser(context.Background(), RegisterInput{AdultConsent: true,
		Name:           "  Alice Wonderland  ",
		Nickname:       "AliceHandle",
		Password:       "secret-123",
		Domain:         string(models.CoolVibes),
		Email:          "Alice@Example.COM",
		RecaptchaToken: "captcha-token",
	})
	if err != nil {
		t.Fatalf("RegisterUser() error = %v", err)
	}

	if token != "issued-token" {
		t.Fatalf("expected issued token, got %q", token)
	}
	if tokenIssuer.userID != userRepo.created.ID || tokenIssuer.publicID != 4242 {
		t.Fatalf("token subject changed: internal=%s public=%d", tokenIssuer.userID, tokenIssuer.publicID)
	}
	if user == nil || user.PublicID != 4242 {
		t.Fatalf("expected created user public id 4242, got %#v", user)
	}
	if userRepo.created == nil {
		t.Fatalf("expected user to be persisted")
	}
	if userRepo.created.Password != "hashed:secret-123" {
		t.Fatalf("expected hashed password, got %q", userRepo.created.Password)
	}
	if userRepo.created.UserName != "alicehandle" {
		t.Fatalf("UserName = %q, want normalized nickname %q", userRepo.created.UserName, "alicehandle")
	}
	if userRepo.created.DisplayName != "Alice Wonderland" {
		t.Fatalf("DisplayName = %q, want trimmed name %q", userRepo.created.DisplayName, "Alice Wonderland")
	}
	if userRepo.checkedUsername != "alicehandle" {
		t.Fatalf("username uniqueness input = %q, want %q", userRepo.checkedUsername, "alicehandle")
	}
	if userRepo.checkedEmail != "alice@example.com" {
		t.Fatalf("email uniqueness input = %q, want %q", userRepo.checkedEmail, "alice@example.com")
	}
	if userRepo.checkedNameOrMail != "" {
		t.Fatalf("combined identity lookup should not be used, got %q", userRepo.checkedNameOrMail)
	}
	wantCaptchaToken := "captcha-token"
	if captcha.token != wantCaptchaToken {
		t.Fatalf("captcha token = %q, want %q", captcha.token, wantCaptchaToken)
	}
	if len(events.events) != 1 {
		t.Fatalf("expected registration event, got %d", len(events.events))
	}
}

func TestRegisterUserRejectsUsernameAndEmailCollisionsSeparately(t *testing.T) {
	tests := []struct {
		name             string
		usernameExists   bool
		emailExists      bool
		wantErr          error
		wantCheckedEmail string
	}{
		{
			name:           "username",
			usernameExists: true,
			wantErr:        ErrUsernameAlreadyExists,
		},
		{
			name:             "email",
			emailExists:      true,
			wantErr:          ErrEmailAlreadyExists,
			wantCheckedEmail: "alice@example.com",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			userRepo := &fakeUserRepository{
				usernameExists: test.usernameExists,
				emailExists:    test.emailExists,
			}
			hasher := &fakePasswordHasher{}
			service := NewUserService(
				userRepo,
				&fakePostRepository{},
				&fakeMediaRepository{},
				&fakeEngagementRepository{},
				&fakeNotificationRepository{},
				WithCaptchaVerifier(&fakeCaptchaVerifier{valid: true}),
				WithPasswordHasher(hasher),
			)

			_, _, err := service.RegisterUser(context.Background(), RegisterInput{AdultConsent: true,
				Name: "Alice", Nickname: "AliceHandle", Password: "secret-123",
				Domain: string(models.CoolVibes), Email: "Alice@Example.COM",
			})
			if !errors.Is(err, test.wantErr) {
				t.Fatalf("RegisterUser() error = %v, want %v", err, test.wantErr)
			}
			if userRepo.checkedUsername != "alicehandle" {
				t.Fatalf("username uniqueness input = %q, want %q", userRepo.checkedUsername, "alicehandle")
			}
			if userRepo.checkedEmail != test.wantCheckedEmail {
				t.Fatalf("email uniqueness input = %q, want %q", userRepo.checkedEmail, test.wantCheckedEmail)
			}
			if userRepo.checkedNameOrMail != "" {
				t.Fatalf("combined identity lookup should not be used, got %q", userRepo.checkedNameOrMail)
			}
			if hasher.hashedRaw != "" {
				t.Fatalf("password should not be hashed after an identity collision, got %q", hasher.hashedRaw)
			}
			if userRepo.created != nil {
				t.Fatal("user should not be persisted after an identity collision")
			}
		})
	}
}

func TestRegisterUserRespectsCaptchaEnabled(t *testing.T) {
	userRepo := &fakeUserRepository{}
	service := NewUserService(
		userRepo,
		&fakePostRepository{},
		&fakeMediaRepository{},
		&fakeEngagementRepository{},
		&fakeNotificationRepository{},
		WithCaptchaVerifier(&fakeCaptchaVerifier{valid: false}),
		WithPasswordHasher(&fakePasswordHasher{}),
		WithTokenIssuer(&fakeTokenIssuer{token: "issued-token"}),
		WithPublicIDGenerator(&fakePublicIDGenerator{next: 4242}),
	)

	_, _, err := service.RegisterUser(context.Background(), RegisterInput{AdultConsent: true,
		Name: "alice", Nickname: "Alice", Password: "secret-123", Domain: string(models.CoolVibes), Email: "alice@example.com",
	})
	if !errors.Is(err, constants.ErrInvalidCaptcha) || userRepo.created != nil {
		t.Fatalf("invalid proof accepted: %v", err)
	}
}

func TestRegistrationCaptchaRequiredAndDisabled(t *testing.T) {
	for _, tc := range []struct {
		name     string
		enabled  bool
		verifier ports.CaptchaVerifier
		wantErr  error
	}{
		{"disabled", false, &fakeCaptchaVerifier{valid: false}, nil},
		{"missing verifier", true, nil, ErrCaptchaNotConfigured},
		{"provider unavailable", true, &fakeCaptchaVerifier{err: errors.New("private provider detail")}, ErrCaptchaUnavailable},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &fakeUserRepository{}
			s := NewUserService(repo, nil, nil, nil, nil, WithRegistrationCaptcha(tc.enabled, tc.verifier),
				WithPasswordHasher(&fakePasswordHasher{}), WithTokenIssuer(&fakeTokenIssuer{token: "issued-token"}), WithPublicIDGenerator(&fakePublicIDGenerator{next: 4242}))
			_, _, err := s.RegisterUser(context.Background(), RegisterInput{AdultConsent: true, Name: "Alice", Nickname: "alice", Password: "secret-123", Domain: string(models.CoolVibes)})
			if !errors.Is(err, tc.wantErr) || (repo.created != nil) != (tc.wantErr == nil) {
				t.Fatalf("registration err=%v created=%v", err, repo.created != nil)
			}
		})
	}
}

func TestRegisterUserAppliesNamedReferralCode(t *testing.T) {
	referrerID := uuid.New()
	userRepo := &fakeUserRepository{
		byID:         map[uuid.UUID]*models.User{},
		byNameOrMail: &models.User{ID: referrerID, PublicID: 99, UserName: "dilber"},
	}
	service := NewUserService(
		userRepo,
		&fakePostRepository{},
		&fakeMediaRepository{},
		&fakeEngagementRepository{},
		&fakeNotificationRepository{},
		WithCaptchaVerifier(&fakeCaptchaVerifier{valid: true}),
		WithPasswordHasher(&fakePasswordHasher{}),
		WithTokenIssuer(&fakeTokenIssuer{token: "issued-token"}),
		WithPublicIDGenerator(&fakePublicIDGenerator{next: 4243}),
	)

	user, _, err := service.RegisterUser(context.Background(), RegisterInput{AdultConsent: true,
		Name:           "bob",
		Nickname:       "Bob",
		Password:       "secret-123",
		Domain:         string(models.CoolVibes),
		Email:          "bob@example.com",
		RecaptchaToken: "captcha-token",
		Referral:       "dilber",
	})
	if err != nil {
		t.Fatalf("RegisterUser() error = %v", err)
	}
	if userRepo.referralReferrerID != referrerID {
		t.Fatalf("expected referrer %s, got %s", referrerID, userRepo.referralReferrerID)
	}
	if userRepo.referralReferredID != user.ID {
		t.Fatalf("expected referred user %s, got %s", user.ID, userRepo.referralReferredID)
	}
	if !userRepo.referralReward.Equal(constants.DEFAULT_REFERRAL_REWARD) {
		t.Fatalf("expected referral reward %s, got %s", constants.DEFAULT_REFERRAL_REWARD, userRepo.referralReward)
	}
}

func TestLoginUserVerifiesPasswordAndIssuesToken(t *testing.T) {
	userID := uuid.New()
	userRepo := &fakeUserRepository{
		byUsername: &models.User{ID: userID, PublicID: 55, UserName: "alice", Password: "stored-hash", UserRole: constants.UserRoleUser},
	}
	tokenIssuer := &fakeTokenIssuer{token: "login-token"}
	service := NewUserService(
		userRepo,
		&fakePostRepository{},
		&fakeMediaRepository{},
		&fakeEngagementRepository{},
		&fakeNotificationRepository{},
		WithPasswordHasher(&fakePasswordHasher{compareOK: true}),
		WithTokenIssuer(tokenIssuer),
	)

	user, token, err := service.LoginUser(context.Background(), LoginInput{UserName: "alice", Password: "secret"})
	if err != nil {
		t.Fatalf("LoginUser() error = %v", err)
	}
	if user.ID != userID {
		t.Fatalf("expected logged in user %s, got %s", userID, user.ID)
	}
	if token != "login-token" {
		t.Fatalf("expected login token, got %q", token)
	}
	if tokenIssuer.userID != userID || tokenIssuer.publicID != 55 {
		t.Fatalf("token subject changed: internal=%s public=%d", tokenIssuer.userID, tokenIssuer.publicID)
	}
}

func TestLoginUserRejectsBotsWithoutClaimingTheirPassword(t *testing.T) {
	for _, storedPassword := range []string{"", "stored-bot-hash"} {
		t.Run(storedPassword, func(t *testing.T) {
			userRepo := &fakeUserRepository{
				byUsername: &models.User{ID: uuid.New(), PublicID: 55, UserName: "broadcast-bot", Password: storedPassword, UserRole: constants.UserRoleUser, IsBot: true},
			}
			hasher := &fakePasswordHasher{compareOK: true}
			service := NewUserService(
				userRepo,
				&fakePostRepository{},
				&fakeMediaRepository{},
				&fakeEngagementRepository{},
				&fakeNotificationRepository{},
				WithPasswordHasher(hasher),
				WithTokenIssuer(&fakeTokenIssuer{token: "must-not-be-issued"}),
			)

			user, token, err := service.LoginUser(context.Background(), LoginInput{UserName: "broadcast-bot", Password: "attacker-selected"})
			if !errors.Is(err, ErrInvalidCredentials) || user != nil || token != "" {
				t.Fatalf("LoginUser(bot) = user %#v, token %q, error %v", user, token, err)
			}
			if userRepo.updated != nil || hasher.hashedRaw != "" || hasher.comparedRaw != "" {
				t.Fatalf("bot login mutated or verified credentials: updated=%#v hasher=%#v", userRepo.updated, hasher)
			}
		})
	}
}

func TestLoginUserRejectsSuspendedAccountRolesBeforePasswordVerification(t *testing.T) {
	for _, role := range []constants.UserRole{
		constants.UserRoleBanned,
		constants.UserRoleDeleted,
		constants.UserRolePending,
	} {
		t.Run(string(role), func(t *testing.T) {
			userRepo := &fakeUserRepository{
				byUsername: &models.User{
					ID: uuid.New(), PublicID: 55, UserName: "suspended-user",
					Password: "stored-hash", UserRole: role,
				},
			}
			hasher := &fakePasswordHasher{compareOK: true}
			issuer := &fakeTokenIssuer{token: "must-not-be-issued"}
			service := NewUserService(
				userRepo,
				&fakePostRepository{},
				&fakeMediaRepository{},
				&fakeEngagementRepository{},
				&fakeNotificationRepository{},
				WithPasswordHasher(hasher),
				WithTokenIssuer(issuer),
			)

			user, token, err := service.LoginUser(context.Background(), LoginInput{
				UserName: "suspended-user",
				Password: "correct-password",
			})
			if !errors.Is(err, ErrInvalidCredentials) || user != nil || token != "" {
				t.Fatalf("LoginUser(%s) = user %#v, token %q, error %v", role, user, token, err)
			}
			if hasher.comparedRaw != "" || issuer.userID != uuid.Nil {
				t.Fatalf("suspended account reached password/token path: hasher=%#v issuer=%#v", hasher, issuer)
			}
		})
	}
}

func TestToggleFollowWritesBothSidesAndPublishesEvent(t *testing.T) {
	followerID := uuid.New()
	followeeID := uuid.New()
	userRepo := &fakeUserRepository{
		byPublicID: map[int64]*models.User{
			1: {ID: followerID, PublicID: 1, UserName: "follower"},
			2: {ID: followeeID, PublicID: 2, UserName: "followee"},
		},
	}
	engagementRepo := &fakeEngagementRepository{}
	events := &fakeEventPublisher{}
	service := NewUserService(
		userRepo,
		&fakePostRepository{},
		&fakeMediaRepository{},
		engagementRepo,
		&fakeNotificationRepository{},
		WithEventPublisher(events),
	)

	status, err := service.ToggleFollow(context.Background(), 1, 2)
	if err != nil {
		t.Fatalf("ToggleFollow() error = %v", err)
	}
	if !status {
		t.Fatalf("expected follow status true")
	}
	if len(engagementRepo.reciprocalCalls) != 1 {
		t.Fatalf("expected one atomic reciprocal mutation, got %d", len(engagementRepo.reciprocalCalls))
	}
	call := engagementRepo.reciprocalCalls[0]
	if call.actorID != followerID || call.targetID != followeeID {
		t.Fatalf("unexpected reciprocal mutation IDs: %#v", call)
	}
	pair, err := call.intent.EngagementPair()
	if err != nil || pair.Given != domainuser.EngagementFollowing || pair.Received != domainuser.EngagementFollower {
		t.Fatalf("unexpected follow pair: %+v, %v", pair, err)
	}
	if len(events.events) != 1 {
		t.Fatalf("expected follow event, got %d", len(events.events))
	}
}

func TestToggleFollowRejectsSelfInteraction(t *testing.T) {
	service := NewUserService(
		&fakeUserRepository{},
		&fakePostRepository{},
		&fakeMediaRepository{},
		&fakeEngagementRepository{},
		&fakeNotificationRepository{},
	)

	_, err := service.ToggleFollow(context.Background(), 1, 1)
	if err == nil {
		t.Fatalf("expected self follow to fail")
	}
	if err.Error() == constants.ErrUnknown.String() {
		t.Fatalf("expected domain self interaction error, got %v", err)
	}
}

func TestRegistrationDoesNotSilentlyLoseReferralReward(t *testing.T) {
	for _, scenario := range []string{"reward failure", "unknown code", "lookup failure"} {
		t.Run(scenario, func(t *testing.T) {
			userRepo := &fakeUserRepository{byNameOrMail: &models.User{ID: uuid.New(), PublicID: 99, UserName: "referrer"}}
			expected := ports.ErrRegistrationPersistence
			switch scenario {
			case "reward failure":
				userRepo.referralErr = errors.New("reward transaction failed")
			case "unknown code":
				userRepo.byNameOrMailErr = ports.ErrNotFound
				expected = domainuser.ErrInvalidReferralCode
			case "lookup failure":
				userRepo.byNameOrMailErr = errors.New("database unavailable")
			}
			service := NewUserService(userRepo, &fakePostRepository{}, &fakeMediaRepository{}, &fakeEngagementRepository{}, &fakeNotificationRepository{},
				WithCaptchaVerifier(&fakeCaptchaVerifier{valid: true}), WithPasswordHasher(&fakePasswordHasher{}), WithTokenIssuer(&fakeTokenIssuer{token: "token"}), WithPublicIDGenerator(&fakePublicIDGenerator{next: 4243}))
			user, token, err := service.RegisterUser(context.Background(), RegisterInput{AdultConsent: true, Name: "New user", Nickname: "new_user", Password: "secret-123", Domain: string(models.CoolVibes), Referral: "referrer", Captcha: "captcha"})
			if !errors.Is(err, expected) {
				t.Fatalf("registration error = %v, want %v", err, expected)
			}
			if user != nil || token != "" || userRepo.created != nil {
				t.Fatal("failed reward yielded a registered account or token")
			}
		})
	}
}
