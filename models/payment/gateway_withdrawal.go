package payment

import (
	"core/constants"
	"core/domain/wallet"
	"encoding/json"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

const (
	WithdrawalSubmitting = "submitting"
	WithdrawalPending    = "pending"
	WithdrawalProcessing = "processing"
	WithdrawalReview     = "review"
	WithdrawalFinalized  = "finalized"
	WithdrawalRejected   = "rejected"
	WithdrawalFailed     = "failed"
)

type WithdrawalTerms struct {
	Chain    string `json:"chain"`
	ChainID  int64  `json:"chain_id"`
	Asset    string `json:"asset"`
	Token    string `json:"token,omitempty"`
	Decimals int    `json:"decimals"`
	Units    int64  `json:"units"`
	Quote    string `json:"quote"`
}

type WithdrawalConfig struct {
	MerchantID, DomainID uuid.UUID
	Terms                WithdrawalTerms
}

// Amount is the reserved local balance. AssetAmount is the exact decimal
// sent to Kewl. Keep the original terms even if the configuration changes.
type GatewayWithdrawal struct {
	CashReserved bool            `gorm:"not null;default:false"`
	ID           uuid.UUID       `gorm:"type:uuid;primaryKey"`
	UserID       uuid.UUID       `gorm:"type:uuid;not null;index:withdrawal_history,priority:1"`
	MerchantID   uuid.UUID       `gorm:"type:uuid;not null"`
	DomainID     uuid.UUID       `gorm:"type:uuid;not null"`
	PayoutID     *uuid.UUID      `gorm:"type:uuid;uniqueIndex"`
	Terms        WithdrawalTerms `gorm:"embedded"`
	Address      string          `gorm:"size:256;not null"`
	Amount       decimal.Decimal `gorm:"type:numeric(38,18);not null"`
	AssetAmount  string          `gorm:"size:40;not null"`
	AmountRaw    string          `gorm:"size:38;not null"`
	Status       string          `gorm:"size:20;not null"`
	TxHash       string
	ReturnID     *uuid.UUID `gorm:"type:uuid;uniqueIndex"`
	ReturnedAt   *time.Time
	NextCheckAt  *time.Time `gorm:"index"`
	Attempts     int
	CreatedAt    time.Time
	UpdatedAt    time.Time `gorm:"index:withdrawal_history,priority:2,sort:desc"`
}

var payoutAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})(\.[0-9]{1,18})?$`)
var payoutAddress = regexp.MustCompile(`^[A-Za-z0-9]{14,128}$`)
var evmAddress = regexp.MustCompile(`^0x[0-9a-fA-F]{40}$`)

func (cfg WithdrawalConfig) NewWithdrawal(owner uuid.UUID, address, amount, key, quote string) (GatewayWithdrawal, error) {
	var w GatewayWithdrawal
	t := cfg.Terms
	if owner == uuid.Nil {
		return w, constants.ErrUserUnauthorized
	}
	if t.Quote == "" || quote != t.Quote {
		return w, constants.ErrBillingConflict
	}
	request, err := uuid.Parse(key)
	if err != nil || request == uuid.Nil || !payoutAddress.MatchString(address) || !payoutAmount.MatchString(amount) ||
		t.Units <= 0 || t.Decimals < 0 || t.Decimals > wallet.MoneyScale || SameGatewayAddress(address, t.Token) {
		return w, constants.ErrInvalidInput
	}
	switch t.Chain {
	case "bitcoin", "tron", "tron-testnet", "solana": // Kewl validates network-specific encodings.
	default:
		if !evmAddress.MatchString(address) || strings.Trim(address[2:], "0") == "" {
			return w, constants.ErrInvalidInput
		}
	}
	value, err := decimal.NewFromString(amount)
	if err != nil || !value.IsPositive() || value.Exponent() < -int32(t.Decimals) {
		return w, constants.ErrInvalidInput
	}
	debit := value.Mul(decimal.NewFromInt(t.Units))
	if wallet.ValidateMoneyRepresentation(debit) != nil {
		return w, constants.ErrInvalidInput
	}
	return GatewayWithdrawal{
		ID: uuid.NewSHA1(owner, []byte("withdrawal:"+request.String())), UserID: owner, MerchantID: cfg.MerchantID, DomainID: cfg.DomainID,
		Terms: t, Address: address, Amount: debit, AssetAmount: value.String(), AmountRaw: value.Shift(int32(t.Decimals)).String(),
		Status: WithdrawalSubmitting,
	}, nil
}

const payoutPrefix = "cv-payout-"

func (w GatewayWithdrawal) Key() string  { return payoutPrefix + w.ID.String() }
func (w GatewayWithdrawal) Closed() bool { return w.Status == WithdrawalFinalized || w.ReturnID != nil }

// The API response uses payout_id/token_address. Signed lifecycle events use
// entity_id/token. Normalize those two fields before matching the hold.
type PayoutReceipt struct {
	ID            uuid.UUID `json:"payout_id"`
	DomainID      uuid.UUID `json:"domain_id"`
	MerchantID    uuid.UUID `json:"merchant_id"`
	Key           string    `json:"idempotency_key"`
	Status        string    `json:"status"`
	Chain         string    `json:"chain"`
	Symbol        string    `json:"symbol"`
	Token         string    `json:"token_address"`
	Decimals      int       `json:"decimals"`
	Address       string    `json:"to_address"`
	Raw           string    `json:"amount_raw"`
	TxHash        string    `json:"tx_hash"`
	BroadcastedAt string    `json:"broadcasted_at"`
	FinalizedAt   string    `json:"finalized_at"`
}

func (e GatewayEvent) Payout() (uuid.UUID, PayoutReceipt, bool) {
	var body struct {
		PayoutReceipt
		EntityType     string    `json:"entity_type"`
		EntityID       uuid.UUID `json:"entity_id"`
		TokenAddress   string    `json:"token"`
		ResourceStatus string    `json:"resource_status"`
	}
	if e.EventVersion != "v1" || e.ResourceType != "payout" || json.Unmarshal([]byte(e.Payload), &body) != nil ||
		body.EntityType != "payout" || body.EntityID.String() != e.ResourceID || body.ResourceStatus != body.Status {
		return uuid.Nil, PayoutReceipt{}, false
	}
	expected := map[string]string{"pending": "payout.requested.v1", "processing": "payout.broadcast.v1", "finalized": "payout.finalized.v1", "rejected": "payout.rejected.v1", "failed": "payout.failed.v1"}
	key, ok := strings.CutPrefix(body.Key, payoutPrefix)
	id, err := uuid.Parse(key)
	r := body.PayoutReceipt
	r.ID, r.Token = body.EntityID, body.TokenAddress
	return id, r, ok && err == nil && expected[r.Status] == e.EventType && e.DomainID == r.DomainID && e.MerchantID == r.MerchantID
}

func (w GatewayWithdrawal) Matches(r PayoutReceipt) bool {
	return r.ID != uuid.Nil && (w.PayoutID == nil || *w.PayoutID == r.ID) && r.DomainID == w.DomainID && r.MerchantID == w.MerchantID &&
		r.Key == w.Key() && r.Raw == w.AmountRaw && r.Chain == w.Terms.Chain && r.Symbol == w.Terms.Asset && r.Decimals == w.Terms.Decimals &&
		SameGatewayAddress(w.Address, r.Address) && SameGatewayAddress(w.Terms.Token, r.Token) &&
		(w.TxHash == "" || w.TxHash == r.TxHash)
}

// Review of an already identified payout is sticky. Another poll or a
// delayed "pending" event cannot prove that an approved transfer was unsent.
// Review without a payout ID is a creation timeout, so the first verified
// response can still establish that the request was rejected before dispatch.
func (w GatewayWithdrawal) NextStatus(r PayoutReceipt) string {
	if w.Closed() {
		return w.Status
	}
	reviewingPayout := w.Status == WithdrawalReview && w.PayoutID != nil
	beforeDispatch := !reviewingPayout && w.Status != WithdrawalProcessing &&
		w.TxHash == "" && r.TxHash == "" && r.BroadcastedAt == "" && r.FinalizedAt == ""
	finalized, err := time.Parse(time.RFC3339Nano, r.FinalizedAt)
	hasFinality := err == nil && !finalized.IsZero() && strings.TrimSpace(r.TxHash) != ""
	switch r.Status {
	case WithdrawalPending:
		if beforeDispatch {
			return WithdrawalPending
		}
	case WithdrawalProcessing:
		if !reviewingPayout {
			return WithdrawalProcessing
		}
	case WithdrawalRejected:
		if beforeDispatch {
			return WithdrawalRejected
		}
		return WithdrawalReview
	case WithdrawalFailed:
		if hasFinality || beforeDispatch {
			return WithdrawalFailed
		}
		return WithdrawalReview
	case WithdrawalFinalized:
		if hasFinality {
			return WithdrawalFinalized
		}
		return WithdrawalReview
	}
	return w.Status
}
