package ports

import (
	"context"
	domainevents "core/domain/events"
	domainmedia "core/domain/media"
	domainuser "core/domain/user"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type CaptchaVerifier interface {
	VerifyCaptcha(ctx context.Context, response string) (bool, error)
}

type PasswordHasher interface {
	HashPassword(raw string) (string, error)
	ComparePassword(hashed string, raw string) (bool, error)
}

type TokenIssuer interface {
	GenerateUserToken(userID uuid.UUID, publicID int64) (string, error)
}

type UserTokenDecoder interface {
	DecodeUserPublicID(ctx context.Context, token string) (int64, error)
}

// SessionIdentity is derived exclusively from a verified signed token.
// The bearer credential itself never reaches storage or the socket registry.
type SessionIdentity struct {
	Key        string
	UserID     uuid.UUID
	PublicID   int64
	ValidUntil time.Time
}

type SessionTokenDecoder interface {
	DecodeSession(token string) (SessionIdentity, error)
}

type SessionRevocationObserver interface {
	DisconnectSession(key string)
}

// SessionUser is the narrow read model required by authenticated request hot
// paths. Sensitive credentials and large profile collections intentionally do
// not cross the session repository boundary.
type SessionUser struct {
	PrivacyLevel     string
	ID               uuid.UUID
	PublicID         int64
	Domain           domainuser.DomainKind
	UserName         string
	DisplayName      string
	DefaultLanguage  string
	PreferencesFlags string
	Role             string
	IsBot            bool
	Balance          decimal.Decimal
	HasLocation      bool
}

type SessionRepository interface {
	GetSessionUserByPublicID(ctx context.Context, identity SessionIdentity) (*SessionUser, error)
	RevokeSession(ctx context.Context, identity SessionIdentity) error
	UpdateLocation(ctx context.Context, userID uuid.UUID, ip string) error
}

type PublicIDGenerator interface {
	GeneratePublicID() int64
}

type RemoteImageFetcher interface {
	FetchImage(ctx context.Context, imageURL string) (*domainmedia.UploadedFile, error)
}

type EventPublisher interface {
	Publish(ctx context.Context, events ...domainevents.Event) error
}

type EventPublisherFunc func(ctx context.Context, events ...domainevents.Event) error

func (f EventPublisherFunc) Publish(ctx context.Context, events ...domainevents.Event) error {
	return f(ctx, events...)
}

func NoopEventPublisher() EventPublisher {
	return EventPublisherFunc(func(context.Context, ...domainevents.Event) error {
		return nil
	})
}
