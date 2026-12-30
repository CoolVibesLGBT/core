package types

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// WalletEntry is an account holder's movement, including reserved withdrawals.
// Decimal amounts are sent as strings. No peer, replay keys or payment data.
type WalletEntry struct {
	Status    string          `json:"status,omitempty"`
	ID        uuid.UUID       `json:"id"`
	Kind      string          `json:"kind"`
	Incoming  bool            `json:"incoming"`
	Amount    decimal.Decimal `json:"amount"`
	CreatedAt time.Time       `json:"created_at"`
}

type WalletPage struct {
	Withdrawable decimal.Decimal
	Balance      decimal.Decimal
	Entries      []WalletEntry
	Next         *MatchListCursor
}
