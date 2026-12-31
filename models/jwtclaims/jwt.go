package jwtclaims

import (
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
)

// StandardClaims keeps the wire format of existing tokens and, because
// models.User embeds it, the users table columns. The JWT library's own
// RegisteredClaims would change both.
type StandardClaims struct {
	Audience  string `json:"aud,omitempty"`
	ExpiresAt int64  `json:"exp,omitempty"`
	Id        string `json:"jti,omitempty"`
	IssuedAt  int64  `json:"iat,omitempty"`
	Issuer    string `json:"iss,omitempty"`
	NotBefore int64  `json:"nbf,omitempty"`
	Subject   string `json:"sub,omitempty"`
}

var _ jwt.Claims = StandardClaims{}

func numericDate(seconds int64) *jwt.NumericDate {
	if seconds == 0 {
		return nil
	}
	return jwt.NewNumericDate(time.Unix(seconds, 0))
}

func (c StandardClaims) GetExpirationTime() (*jwt.NumericDate, error) {
	return numericDate(c.ExpiresAt), nil
}

func (c StandardClaims) GetIssuedAt() (*jwt.NumericDate, error) {
	return numericDate(c.IssuedAt), nil
}

func (c StandardClaims) GetNotBefore() (*jwt.NumericDate, error) {
	return numericDate(c.NotBefore), nil
}

func (c StandardClaims) GetIssuer() (string, error) { return c.Issuer, nil }

func (c StandardClaims) GetSubject() (string, error) { return c.Subject, nil }

func (c StandardClaims) GetAudience() (jwt.ClaimStrings, error) {
	if c.Audience == "" {
		return nil, nil
	}
	return jwt.ClaimStrings{c.Audience}, nil
}

type JWTClaims struct {
	Name string `json:"name"`
	StandardClaims
}

type UserJWTClaims struct {
	UserID   uuid.UUID `json:"user_id"`
	PublicID int64     `json:"public_id"`
	StandardClaims
}
