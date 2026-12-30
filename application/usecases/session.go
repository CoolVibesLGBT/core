package usecases

import (
	"context"
	"core/application/ports"
	"core/constants"
	domainuser "core/domain/user"
	"core/models"
	"errors"
)

type SessionService struct {
	users        ports.SessionRepository
	tokenDecoder ports.SessionTokenDecoder
	observers    []ports.SessionRevocationObserver
}

func NewSessionService(users ports.SessionRepository, tokenDecoder ports.SessionTokenDecoder, observers ...ports.SessionRevocationObserver) *SessionService {
	return &SessionService{users: users, tokenDecoder: tokenDecoder, observers: observers}
}

type ResolvedSession struct {
	User        *models.User
	hasLocation bool
	identity    ports.SessionIdentity
}

func (s *SessionService) ResolveUser(ctx context.Context, token string) (*ResolvedSession, error) {
	identity, err := s.tokenDecoder.DecodeSession(token)
	if err != nil || identity.Key == "" || identity.PublicID <= 0 {
		return nil, ErrSessionUserNotFound
	}
	user, err := s.users.GetSessionUserByPublicID(ctx, identity)
	if errors.Is(err, ports.ErrNotFound) {
		return nil, ErrSessionUserNotFound
	}
	if err != nil {
		return nil, err
	}
	if user == nil || user.ID != identity.UserID || user.PublicID != identity.PublicID || !domainuser.CanAuthenticate(domainuser.AccountRole(user.Role), user.IsBot) {
		return nil, ErrSessionUserNotFound
	}
	resolved := mapResolvedSession(user)
	if resolved == nil || resolved.User == nil {
		return nil, ErrSessionUserNotFound
	}
	resolved.identity = identity
	return resolved, nil
}

// Private media must use the same account and session checks as the API.
func (s *SessionService) DecodeUserPublicID(ctx context.Context, token string) (int64, error) {
	session, err := s.ResolveUser(ctx, token)
	if err != nil {
		return 0, err
	}
	return session.User.PublicID, nil
}

func (session *ResolvedSession) Key() string {
	if session == nil {
		return ""
	}
	return session.identity.Key
}

func (s *SessionService) Logout(ctx context.Context, session *ResolvedSession) error {
	if session == nil || session.User == nil || session.Key() == "" ||
		session.identity.UserID != session.User.ID || session.identity.PublicID != session.User.PublicID {
		return ErrSessionUserNotFound
	}
	if err := s.users.RevokeSession(ctx, session.identity); err != nil {
		return err
	}
	for _, observer := range s.observers {
		observer.DisconnectSession(session.Key())
	}
	return nil
}

func mapResolvedSession(user *ports.SessionUser) *ResolvedSession {
	if user == nil {
		return nil
	}
	return &ResolvedSession{
		User: &models.User{
			ID:               user.ID,
			PublicID:         user.PublicID,
			Domain:           models.DomainKind(user.Domain),
			UserName:         user.UserName,
			DisplayName:      user.DisplayName,
			DefaultLanguage:  user.DefaultLanguage,
			PreferencesFlags: user.PreferencesFlags,
			UserRole:         constants.UserRole(user.Role),
			PrivacyLevel:     constants.PrivacyLevel(user.PrivacyLevel),
			Balance:          user.Balance,
		},
		hasLocation: user.HasLocation,
	}
}

func (s *SessionService) TrackLocation(ctx context.Context, session *ResolvedSession, ip string) error {
	if session == nil || session.User == nil || session.hasLocation {
		return nil
	}
	if err := s.users.UpdateLocation(ctx, session.User.ID, ip); err != nil {
		return err
	}
	session.hasLocation = true
	return nil
}
