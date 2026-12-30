package repositories

import (
	"context"
	"core/application/ports"
	"core/application/types"
	"core/constants"
	"core/helpers"
	"core/models"
	"core/models/payment"
	"database/sql"
	"github.com/google/uuid"

	"gorm.io/gorm"
)

type PaymentRepository struct {
	guard            *WalletGuard
	publishWallet    func(int64)
	db               *gorm.DB
	snowFlakeNode    *helpers.Node
	mediaRepo        *MediaRepository
	userRepo         *UserRepository
	notificationRepo *NotificationRepository
}

func (r *PaymentRepository) DB() *gorm.DB {
	return r.db
}

func (r *PaymentRepository) Node() *helpers.Node {
	return r.snowFlakeNode
}

func NewPaymentRepository(db *gorm.DB, snowFlakeNode *helpers.Node, mediaRepo *MediaRepository, userRepo *UserRepository, notificationRepo *NotificationRepository) *PaymentRepository {
	return &PaymentRepository{db: db, snowFlakeNode: snowFlakeNode, mediaRepo: mediaRepo, userRepo: userRepo, notificationRepo: notificationRepo}
}

func (r *PaymentRepository) ProcessPayment(paymentKind payment.PaymentKind, authUser models.User) error {
	return ports.ErrPaymentProcessingNotImplemented
}

func (r *PaymentRepository) GooglePay(authUser models.User) error {
	return r.ProcessPayment(payment.PaymentKind_GOOGLEPAY, authUser)
}

func (r *PaymentRepository) Crypto(authUser models.User) error {
	return r.ProcessPayment(payment.PaymentKind_CRYPTO, authUser)
}

func (r *PaymentRepository) IBAN(authUser models.User) error {
	return r.ProcessPayment(payment.PaymentKind_IBAN, authUser)
}

func (r *PaymentRepository) Transactions(ctx context.Context, userID uuid.UUID, cursor *types.MatchListCursor, limit int) (types.WalletPage, error) {
	if userID == uuid.Nil {
		return types.WalletPage{}, constants.ErrUserUnauthorized
	}
	limit = normalizedMatchLimit(limit)
	page := types.WalletPage{Entries: make([]types.WalletEntry, 0, limit+1)}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var account models.User
		if err := tx.Select("balance", "withdrawable_balance").Where("id = ?", userID).Take(&account).Error; err != nil {
			return err
		}
		page.Balance = account.Balance
		page.Withdrawable = account.WithdrawableBalance
		// Only payment-backed engagements can appear here. A referral is
		// created on approval and is a credit, never a debit to the invitee.
		engagements := tx.Model(&models.EngagementDetail{}).
			Select("id, kind::text AS kind, '' AS status, created_at, (engagee_id = ?) AS incoming, details->>'amount' AS amount", userID).
			Where("dedupe_key IS NOT NULL AND details->>'amount' IS NOT NULL").
			Where(`((kind = ? AND details->>'resulting_balance' IS NOT NULL)
                OR (kind = ? AND dedupe_key LIKE 'broadcast-gift:%')
                OR (kind = ? AND engagee_id = ?))`,
				models.EngagementKindTip, models.EngagementKindGift, models.EngagementKindReferral, userID).
			Where("(engager_id = ? OR engagee_id = ?)", userID, userID)
		deposits := tx.Model(&payment.GatewayCredit{}).Select("id, 'deposit' AS kind, '' AS status, created_at, true AS incoming, amount::text AS amount").Where("user_id = ?", userID)
		withdrawals := tx.Model(&payment.GatewayWithdrawal{}).
			Select("id, 'withdrawal' AS kind, status, updated_at AS created_at, false AS incoming, amount::text AS amount").
			Where("user_id = ?", userID)
		returns := tx.Model(&payment.GatewayWithdrawal{}).
			Select("return_id AS id, 'withdrawal_return' AS kind, '' AS status, returned_at AS created_at, true AS incoming, amount::text AS amount").
			Where("user_id = ? AND returned_at IS NOT NULL", userID)
		q := tx.Table("(? UNION ALL ? UNION ALL ? UNION ALL ?) AS movements", engagements, deposits, withdrawals, returns)
		if cursor != nil {
			if cursor.DetailID == uuid.Nil {
				q = q.Where("created_at < ?", cursor.OccurredAt)
			} else {
				q = q.Where("(created_at, id) < (?, ?)", cursor.OccurredAt, cursor.DetailID)
			}
		}
		if err := q.Order("created_at DESC, id DESC").Limit(limit + 1).Scan(&page.Entries).Error; err != nil {
			return err
		}
		if len(page.Entries) > limit {
			page.Entries = page.Entries[:limit]
			last := page.Entries[limit-1]
			page.Next = &types.MatchListCursor{OccurredAt: last.CreatedAt, DetailID: last.ID}
		}
		return nil
	}, &sql.TxOptions{Isolation: sql.LevelRepeatableRead, ReadOnly: true})
	if err != nil {
		return types.WalletPage{}, err
	}
	return page, nil
}
