package models

import "time"

// RevokedSession holds only the session identifier until the credential
// expires. The primary key also supports idempotent, concurrent logouts.
type RevokedSession struct {
	SessionKey string    `gorm:"primaryKey;size:96"`
	ValidUntil time.Time `gorm:"index;not null"`
}
