package types

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// WalletEntry is the account holder's side of a settled balance movement.
// Decimal amounts are sent as strings. No peer, replay keys or payment data.
type WalletEntry struct {
	ID        uuid.UUID       `json:"id"`
	Kind      string          `json:"kind"`
	Incoming  bool            `json:"incoming"`
	Amount    decimal.Decimal `json:"amount"`
	CreatedAt time.Time       `json:"created_at"`
}

type WalletPage struct {
	Balance decimal.Decimal
	Entries []WalletEntry
	Next    *MatchListCursor
}
