package handlers

import (
	"context"
	"core/adapters/inbound/http/middleware"
	"core/application/ports"
	"core/application/usecases"
	"core/constants"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type logoutSessions struct {
	id      uuid.UUID
	revoked string
	offline bool
}

func (s *logoutSessions) DecodeSession(token string) (ports.SessionIdentity, error) {
	return ports.SessionIdentity{UserID: s.id, PublicID: 123, Key: token, ValidUntil: time.Now().Add(time.Hour)}, nil
}
func (s *logoutSessions) GetSessionUserByPublicID(_ context.Context, identity ports.SessionIdentity) (*ports.SessionUser, error) {
	if s.offline {
		return nil, errors.New("database offline")
	}
	if s.revoked == identity.Key {
		return nil, ports.ErrNotFound
	}
	return &ports.SessionUser{ID: s.id, PublicID: 123, Role: string(constants.UserRoleUser), HasLocation: true}, nil
}
func (s *logoutSessions) RevokeSession(_ context.Context, identity ports.SessionIdentity) error {
	s.revoked = identity.Key
	return nil
}
func (s *logoutSessions) UpdateLocation(context.Context, uuid.UUID, string) error { return nil }

func TestLogoutUsesOnlyAuthenticatedSessionAndFailsClosed(t *testing.T) {
	sessions := &logoutSessions{id: uuid.New()}
	service := usecases.NewSessionService(sessions, sessions)
	app := fiber.New()
	app.Post("/", middleware.AuthMiddleware(service)(HandleLogout(service)))
	request := func(token string, want int) {
		t.Helper()
		req := httptest.NewRequest(http.MethodPost, "/?token=other", nil)
		if token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer closeHandlerResponse(t, res)
		if res.StatusCode != want {
			t.Fatalf("got %d, want %d", res.StatusCode, want)
		}
	}
	request("", 401)
	sessions.offline = true
	request("mine", 503)
	sessions.offline = false
	request("mine", 200)
	if sessions.revoked != "mine" {
		t.Fatal("requested token substituted for authenticated session")
	}
	request("mine", 401)
	request("other", 200)
}
