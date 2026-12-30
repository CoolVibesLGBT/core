package usecases

import (
	"context"
	"core/application/ports"
	"core/constants"
	"core/models/payment"
	"time"

	"github.com/google/uuid"
)

type PremiumStatus struct {
	Available bool `json:"available"`
	Active    bool `json:"active"`
	Manage    bool `json:"manage"`
}

func (s *PaymentService) WithPremiumGateway(gateway ports.PremiumGateway) *PaymentService {
	s.gateway = gateway
	return s
}

func (s *PaymentService) PremiumStatus(ctx context.Context, userID uuid.UUID) (PremiumStatus, error) {
	if userID == uuid.Nil {
		return PremiumStatus{}, constants.ErrUserUnauthorized
	}
	if s == nil || s.gateway == nil {
		return PremiumStatus{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	a, err := s.syncPremium(ctx, userID)
	if err != nil {
		return PremiumStatus{}, err
	}
	return PremiumStatus{Available: true, Active: a.IsPremium, Manage: a.Manage}, nil
}

// Treat every delivery as a reason to read current state. An old event, a
// duplicate, or a browser return URL can never grant access by itself.
func (s *PaymentService) syncPremium(ctx context.Context, userID uuid.UUID) (payment.PremiumAccount, error) {
	a, err := s.paymentRepo.PremiumAccount(ctx, userID)
	if err != nil || a.CustomerID == "" {
		return a, err
	}
	if a.Live != s.gateway.Live() {
		return a, constants.ErrBillingConflict
	}
	state, err := s.gateway.Subscriptions(ctx, a.CustomerID)
	if err != nil {
		return a, err
	}
	a.Manage = state.Manage
	manual := a.IsPremium && !a.Granted
	a.Granted = state.Active && !manual
	if err := s.paymentRepo.SavePremium(ctx, a); err != nil {
		return a, err
	}
	a.Version++
	a.IsPremium = manual || a.Granted
	return a, nil
}

func (s *PaymentService) PremiumLink(ctx context.Context, userID uuid.UUID, plan string) (string, error) {
	if userID == uuid.Nil {
		return "", constants.ErrUserUnauthorized
	}
	if plan != "monthly" && plan != "yearly" && plan != "portal" {
		return "", constants.ErrInvalidInput
	}
	if s == nil || s.gateway == nil {
		return "", constants.ErrBillingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	a, err := s.syncPremium(ctx, userID)
	if err != nil {
		return "", err
	}
	if plan == "portal" {
		if !a.Manage || a.CustomerID == "" {
			return "", constants.ErrBillingConflict
		}
		return s.gateway.Portal(ctx, a.CustomerID)
	}
	if a.IsPremium || a.Manage {
		return "", constants.ErrBillingConflict
	}
	if a.CustomerID == "" {
		a.Live = s.gateway.Live()
		a.CustomerID, err = s.gateway.CreateCustomer(ctx, userID)
		if err != nil {
			return "", err
		}
		if err = s.paymentRepo.SavePremium(ctx, a); err != nil {
			return "", err
		}
		a.Version++
	}
	link, err := s.gateway.Checkout(ctx, &a, plan)
	if err != nil {
		return "", err
	}
	if err = s.paymentRepo.SavePremium(ctx, a); err != nil {
		return "", err
	}
	return link, nil
}

func (s *PaymentService) StripeWebhook(ctx context.Context, thin bool, body []byte, signature string) error {
	if s == nil || s.gateway == nil {
		return constants.ErrBillingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	customer, err := s.gateway.EventCustomer(ctx, thin, body, signature)
	if err != nil || customer == "" {
		return err
	}
	owner, err := s.paymentRepo.PremiumOwner(ctx, customer)
	if err != nil || owner == uuid.Nil {
		return err
	}
	_, err = s.syncPremium(ctx, owner)
	return err
}
