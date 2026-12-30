package usecases

import (
	"context"
	"core/constants"
	"core/models/payment"
	"log"
	"time"

	"github.com/google/uuid"
)

type PayoutProvider interface {
	WithdrawalConfig() payment.WithdrawalConfig
	SyncPayout(context.Context, payment.GatewayWithdrawal) (payment.PayoutReceipt, bool, error)
}

type WithdrawalStore interface {
	WalletSecurity(context.Context, uuid.UUID, payment.WithdrawalConfig, payment.WalletRequest) (payment.WalletStep, error)
	DispatchPayout(context.Context, payment.GatewayWithdrawal, func()) error
	ReserveWithdrawal(context.Context, payment.GatewayWithdrawal, payment.WalletProof) (payment.GatewayWithdrawal, bool, error)
	RecordWithdrawal(context.Context, payment.GatewayWithdrawal, payment.PayoutReceipt, bool) (payment.GatewayWithdrawal, error)
	ClaimWithdrawal(context.Context, payment.WithdrawalConfig) (payment.GatewayWithdrawal, bool, error)
}

func (s *PaymentService) WithWithdrawals(provider PayoutProvider, store WithdrawalStore) *PaymentService {
	s.payouts, s.withdrawals = provider, store
	return s
}

func (s *PaymentService) WithdrawalOptions() *payment.WithdrawalTerms {
	if s.payouts == nil || s.withdrawals == nil {
		return nil
	}
	cfg := s.payouts.WithdrawalConfig()
	return &cfg.Terms
}

func (s *PaymentService) WalletSecurity(ctx context.Context, id uuid.UUID, in payment.WalletRequest) (payment.WalletStep, error) {
	if s.WithdrawalOptions() == nil {
		return payment.WalletStep{}, constants.ErrBillingUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	return s.withdrawals.WalletSecurity(ctx, id, s.payouts.WithdrawalConfig(), in)
}

func (s *PaymentService) Withdraw(ctx context.Context, owner uuid.UUID, address, amount, key, quote string, proof payment.WalletProof) (payment.GatewayWithdrawal, error) {
	if s.WithdrawalOptions() == nil {
		return payment.GatewayWithdrawal{}, constants.ErrBillingUnavailable
	}
	w, err := s.payouts.WithdrawalConfig().NewWithdrawal(owner, address, amount, key, quote)
	if err != nil {
		return w, err
	}
	ctx, cancel := context.WithTimeout(ctx, 14*time.Second)
	defer cancel()
	job, created, err := s.withdrawals.ReserveWithdrawal(ctx, w, proof)
	if err != nil || !created {
		return job, err
	}
	return s.syncWithdrawal(ctx, job)
}

func (s *PaymentService) syncWithdrawal(ctx context.Context, job payment.GatewayWithdrawal) (payment.GatewayWithdrawal, error) {
	var receipt payment.PayoutReceipt
	var denied bool
	var err error
	sync := func() { receipt, denied, err = s.payouts.SyncPayout(ctx, job) }
	if job.PayoutID == nil {
		if gateErr := s.withdrawals.DispatchPayout(ctx, job, sync); gateErr != nil {
			return job, gateErr
		}
	} else {
		sync()
	}
	if err != nil {
		log.Printf("Kewl payout awaiting reconciliation, withdrawal %s, attempt %d", job.ID, job.Attempts)
		receipt, denied = payment.PayoutReceipt{}, false
	}
	return s.withdrawals.RecordWithdrawal(ctx, job, receipt, denied)
}

// Recover abandoned dispatches and missed webhooks after restart.
func (s *PaymentService) ReconcileWithdrawals(ctx context.Context) {
	if s.WithdrawalOptions() == nil {
		return
	}
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for i := 0; i < 25 && ctx.Err() == nil; i++ {
				job, found, err := s.withdrawals.ClaimWithdrawal(ctx, s.payouts.WithdrawalConfig())
				if err != nil {
					log.Print("Unable to claim Kewl payout for reconciliation")
					break
				}
				if !found {
					break
				}
				if _, err := s.syncWithdrawal(ctx, job); err != nil {
					log.Printf("Unable to record Kewl payout for withdrawal %s", job.ID)
					break
				}
			}
		}
	}
}
