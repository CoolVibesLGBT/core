package auth

import (
	"core/application/ports"
	"core/helpers"
	"strconv"
	"time"

	"github.com/google/uuid"
)

type TokenDecoder struct{}

func (TokenDecoder) DecodeSession(token string) (ports.SessionIdentity, error) {
	claims, err := helpers.DecodeUserJWT(token)
	if err != nil {
		return ports.SessionIdentity{}, err
	}
	key := claims.Id
	if key == "" {
		// Existing installations issued one distinct token per account and
		// second. Preserve those sessions until their own logout or expiry.
		key = "legacy:" + claims.UserID.String() + ":" + strconv.FormatInt(claims.IssuedAt, 10)
	} else if _, err := uuid.Parse(key); err != nil {
		return ports.SessionIdentity{}, helpers.ErrInvalidUserJWTClaims
	}
	return ports.SessionIdentity{
		Key: key, UserID: claims.UserID, PublicID: claims.PublicID,
		// Retain the denial record beyond the decoder's clock-skew window.
		ValidUntil: time.Unix(claims.ExpiresAt, 0).UTC().Add(time.Minute),
	}, nil
}
