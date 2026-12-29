package handlers

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"core/application/usecases"
	"core/constants"
	"core/models"
	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

func TestInvalidOrMissingAdultConsentHasNoSideEffects(t *testing.T) {
	for _, value := range []string{"", "false", "1", "TRUE", " true "} {
		repo := &authHandlerUserRepo{}
		captcha := &authHandlerCaptcha{}
		service := usecases.NewUserService(repo, &handlerPostRepo{}, &handlerMediaRepo{}, &handlerEngagementRepo{},
			&handlerNotificationRepo{}, usecases.WithCaptchaVerifier(captcha))
		fields := map[string]string{"name": "Alice", "nickname": "alice", "password": "Safe-1234",
			"domain": string(models.CoolVibes), "recaptchaToken": "must-not-be-sent"}
		if value != "" {
			fields["adult_consent"] = value
		}
		response := performMultipartHandlerRequest(t, HandleRegister(service), nil, fields, nil)
		if response.StatusCode != http.StatusBadRequest || captcha.token != "" || repo.created != nil {
			t.Errorf("consent %q: got %d, captcha called = %t, stored = %t", value, response.StatusCode, captcha.token != "", repo.created != nil)
		}
	}
}

func TestAccountProjectionKeepsDateAndControlsPrivate(t *testing.T) {
	birth := time.Date(1999, 4, 11, 0, 0, 0, 0, time.UTC)
	user := &models.User{ID: uuid.New(), PublicID: 55, DateOfBirth: &birth, HideNearby: true, HideOnlineStatus: true, MuteChatNotifications: true, MutePushNotifications: true}
	public, err := json.Marshal(usecases.UserProfileResponse(user))
	if err != nil {
		t.Fatal(err)
	}
	private, err := json.Marshal(usecases.AuthUserResponse(user))
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"date_of_birth", "1999-04-11", "hide_online_status", "hide_nearby", "mute_chat_notifications", "mute_push_notifications"} {
		if bytes.Contains(public, []byte(key)) || !bytes.Contains(private, []byte(key)) {
			t.Errorf("incorrect projection of %s", key)
		}
	}
	if !bytes.Contains(public, []byte(`"age":`)) {
		t.Fatal("public age missing")
	}
	user.HideNearby = false
	private, err = json.Marshal(usecases.AuthUserResponse(user))
	if err != nil || !bytes.Contains(private, []byte(`"hide_nearby":false`)) {
		t.Fatal("off control is missing")
	}
}

func TestSessionReadOutageDoesNotInvalidateCredentials(t *testing.T) {
	repo := &authHandlerUserRepo{getByIDErr: errors.New("database unavailable")}
	service := usecases.NewUserService(repo, &handlerPostRepo{}, &handlerMediaRepo{}, &handlerEngagementRepo{}, &handlerNotificationRepo{})
	for _, handler := range []fiber.Handler{HandleAuthCheck(service), HandleUserInfo(service)} {
		response := performMultipartHandlerRequest(t, handler, &models.User{ID: uuid.New()}, nil, nil)
		if response.StatusCode != http.StatusServiceUnavailable {
			t.Errorf("account read error returned %d", response.StatusCode)
		}
	}
}

type selectionRepo struct {
	authHandlerUserRepo
	owner     uuid.UUID
	item      string
	enabled   bool
	changeErr error
}

func (r *selectionRepo) UpsertUserPreference(_ context.Context, owner uuid.UUID, item string, enabled bool) error {
	r.owner, r.item, r.enabled = owner, item, enabled
	return r.changeErr
}

func TestPreferenceWriteTargetsSessionOwnerAndRejectsBadFields(t *testing.T) {
	owner := &models.User{ID: uuid.New(), PublicID: 777, PreferencesFlags: "08"}
	item := uuid.NewString()
	for _, tc := range []struct {
		id, enabled string
		failure     error
		status      int
	}{
		{item, "true", nil, http.StatusOK},
		{item, "false", nil, http.StatusOK},
		{item, "1", nil, http.StatusBadRequest},
		{"invalid", "true", nil, http.StatusBadRequest},
		{item, "true", constants.ErrPreferenceItemNotFound, http.StatusNotFound},
	} {
		repo := &selectionRepo{authHandlerUserRepo: authHandlerUserRepo{byID: map[uuid.UUID]*models.User{owner.ID: owner}}, changeErr: tc.failure}
		service := usecases.NewUserService(repo, &handlerPostRepo{}, &handlerMediaRepo{}, &handlerEngagementRepo{}, &handlerNotificationRepo{})
		response := performMultipartHandlerRequest(t, HandleSetUserPreferences(service), owner, map[string]string{
			"id": tc.id, "bit_index": "999999", "enabled": tc.enabled, "user_id": uuid.NewString(),
		}, nil)
		if response.StatusCode != tc.status {
			t.Fatalf("got %d, want %d", response.StatusCode, tc.status)
		}
		if tc.status == http.StatusBadRequest && repo.owner != uuid.Nil {
			t.Fatal("invalid input reached repository")
		}
		if tc.status == http.StatusOK && (repo.item != item || repo.owner != owner.ID || repo.enabled != (tc.enabled == "true")) {
			t.Fatal("wrong preference mutation")
		}
	}
}
