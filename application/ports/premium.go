package ports

import (
	"context"
	"core/models/payment"

	"github.com/google/uuid"
)

type PremiumStore interface {
	PremiumAccount(ctx context.Context, userID uuid.UUID) (payment.PremiumAccount, error)
	PremiumOwner(ctx context.Context, customerID string) (uuid.UUID, error)
	SavePremium(ctx context.Context, account payment.PremiumAccount) error
}

type SubscriptionState struct {
	Active bool
	Manage bool
}

type PremiumGateway interface {
	StopRenewal(ctx context.Context, account payment.PremiumAccount) error
	Live() bool
	CreateCustomer(ctx context.Context, owner uuid.UUID) (string, error)
	Checkout(ctx context.Context, account *payment.PremiumAccount, plan string) (string, error)
	Portal(ctx context.Context, customerID string) (string, error)
	Subscriptions(ctx context.Context, customerID string) (SubscriptionState, error)
	EventCustomer(ctx context.Context, thin bool, body []byte, signature string) (string, error)
}
