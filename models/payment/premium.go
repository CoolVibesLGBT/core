package payment

import "github.com/google/uuid"

// Each account is bound to a single Stripe customer, created by the server.
// Granted tracks ownership of the Premium flag so cancellations cannot revoke
// an unrelated membership. Only the public flags leave the service.
type PremiumAccount struct {
	UserID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	CustomerID string    `gorm:"uniqueIndex;not null"`
	Live       bool
	SessionID  string
	PriceID    string
	Granted    bool
	Manage     bool
	Version    int64
	IsPremium  bool `gorm:"-"`
}
