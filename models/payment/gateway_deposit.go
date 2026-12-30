package payment

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// GatewayDestination binds one checkout or static wallet to a local account.
// Financial terms are frozen before disclosing the link/address to the client.
type GatewayDestination struct {
	ID         uuid.UUID       `gorm:"type:uuid;primaryKey"`
	UserID     uuid.UUID       `gorm:"type:uuid;not null;index"`
	MerchantID uuid.UUID       `gorm:"type:uuid;not null"`
	DomainID   uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:gateway_wallet"`
	WalletID   uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:gateway_wallet"`
	Customer   string          `gorm:"size:64;not null"`
	PaymentID  *uuid.UUID      `gorm:"type:uuid;uniqueIndex"`
	Amount     decimal.Decimal `gorm:"type:numeric(38,18);not null"`
	Currency   string          `gorm:"size:16;not null"`
	Units      int64           `gorm:"not null"`
	ChainID    int64
	Token      string
	Address    string
	Decimals   int
	CreatedAt  time.Time
}

// Multiple deliveries, or multiple notification types for one transfer,
// may produce only one movement. A checkout can settle only once.
type GatewayCredit struct {
	ID            uuid.UUID       `gorm:"type:uuid;primaryKey"`
	UserID        uuid.UUID       `gorm:"type:uuid;not null;index:gateway_credit_history,priority:1"`
	DestinationID uuid.UUID       `gorm:"type:uuid;not null"`
	DomainID      uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:gateway_transfer;uniqueIndex:gateway_source"`
	EventID       string          `gorm:"size:512;not null"`
	Transfer      string          `gorm:"size:512;not null;uniqueIndex:gateway_transfer"`
	SourceID      uuid.UUID       `gorm:"type:uuid;not null;uniqueIndex:gateway_source"`
	Amount        decimal.Decimal `gorm:"type:numeric(38,18);not null"`
	CreatedAt     time.Time       `gorm:"index:gateway_credit_history,priority:2,sort:desc"`
}
