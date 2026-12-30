package usecases

import (
	"context"
	"core/application/ports"
	"core/application/types"
	"core/constants"
	"core/models"
	"github.com/google/uuid"
)

type PaymentService struct {
	paymentRepo ports.PaymentRepository
	gateway     ports.PremiumGateway
	mediaRepo   ports.MediaRepository
	userRepo    ports.UserRepository
	postRepo    ports.PostRepository
}

func NewPaymentService(
	paymentRepo ports.PaymentRepository,
	userRepo ports.UserRepository,
	postRepo ports.PostRepository,
	mediaRepo ports.MediaRepository) *PaymentService {
	return &PaymentService{paymentRepo: paymentRepo, postRepo: postRepo, mediaRepo: mediaRepo, userRepo: userRepo}
}

func (s *PaymentService) Deposit(author models.User) error {
	return s.paymentRepo.Deposit(author)
}

func (s *PaymentService) Withdraw(author models.User) error {
	return s.paymentRepo.Withdraw(author)
}

func (s *PaymentService) Transactions(ctx context.Context, userID uuid.UUID, cursor *types.MatchListCursor, limit int) (types.WalletPage, error) {
	if userID == uuid.Nil {
		return types.WalletPage{}, constants.ErrUserUnauthorized
	}
	if limit < 1 || limit > constants.MAXIMUM_LIMIT {
		return types.WalletPage{}, constants.ErrInvalidInput
	}
	return s.paymentRepo.Transactions(ctx, userID, cursor, limit)
}
