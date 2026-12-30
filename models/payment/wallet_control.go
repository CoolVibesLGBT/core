package payment

import (
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

// Only the Core process has the key. One challenge can be active per owner.
type WalletFactor struct {
	UserID       uuid.UUID `gorm:"type:uuid;primaryKey"`
	Secret       []byte    `json:"-"`
	Active       bool
	PendingUntil *time.Time
	LastStep     int64
	Failures     int
	LockedUntil  *time.Time
	Challenge    string
	Binding      string
	ValidUntil   *time.Time
	UpdatedAt    time.Time
}

type WalletAddress struct {
	UserID    uuid.UUID `gorm:"type:uuid;primaryKey"`
	Chain     string    `gorm:"size:64;primaryKey"`
	Address   string    `gorm:"size:128;primaryKey"`
	ReadyAt   time.Time
	CreatedAt time.Time
}

type WalletAlert struct {
	ID        uuid.UUID  `gorm:"type:uuid;primaryKey"`
	UserID    *uuid.UUID `gorm:"type:uuid;index"`
	Kind      string     `gorm:"size:64;not null"`
	Reference string     `gorm:"size:160;not null"`
	Dedup     *string    `gorm:"uniqueIndex"`
	CreatedAt time.Time  `gorm:"index"`
}

type WalletProof struct {
	Session, Challenge, Code string
}

type WalletRequest struct {
	Operation, Password, Address, Amount, Key, Quote string
	Proof                                            WalletProof
}

type WalletStep struct {
	State      string          `json:"state"`
	URI        string          `json:"uri,omitempty"`
	Challenge  string          `json:"challenge,omitempty"`
	Until      *time.Time      `json:"until,omitempty"`
	DailyLimit decimal.Decimal `json:"daily_limit"`
	Remaining  decimal.Decimal `json:"remaining"`
	DelayHours int             `json:"delay_hours"`
}

type WalletReconciliation struct {
	DomainID  uuid.UUID `gorm:"type:uuid;primaryKey"`
	CheckedAt *time.Time
	NextRun   time.Time
	Findings  int
	Complete  bool
}

type WalletRefusal string

func (e WalletRefusal) Error() string { return string(e) }
