package usecases

import (
	"context"
	"core/application/types"
	"core/constants"
	"core/models/payment"
	"time"

	"github.com/google/uuid"
)

type DepositProvider interface {
	Options() types.DepositOptions
	Create(context.Context, uuid.UUID, string, string, string) (payment.GatewayDestination, types.DepositResult, error)
}

type DepositStore interface {
	SaveDestination(context.Context, payment.GatewayDestination) error
}

func (s *PaymentService) WithDeposits(provider DepositProvider, store DepositStore) *PaymentService {
	s.deposits, s.destinations = provider, store
	return s
}

func (s *PaymentService) DepositOptions() *types.DepositOptions {
	if s.deposits == nil || s.destinations == nil {
		return nil
	}
	options := s.deposits.Options()
	return &options
}

func (s *PaymentService) CreateDeposit(ctx context.Context, owner uuid.UUID, method, amount, key string) (types.DepositResult, error) {
	if owner == uuid.Nil {
		return types.DepositResult{}, constants.ErrUserUnauthorized
	}
	if s.DepositOptions() == nil {
		return types.DepositResult{}, constants.ErrBillingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 12*time.Second)
	defer cancel()
	d, result, err := s.deposits.Create(ctx, owner, method, amount, key)
	if err != nil {
		return types.DepositResult{}, err
	}
	if d.UserID != owner || d.WalletID == uuid.Nil {
		return types.DepositResult{}, constants.ErrBillingUnavailable
	}
	if err := s.destinations.SaveDestination(ctx, d); err != nil {
		return types.DepositResult{}, err
	}
	return result, nil
}
