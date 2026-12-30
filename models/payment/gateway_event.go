package payment

import (
	"time"

	"github.com/google/uuid"
)

// GatewayEvent is a verified crypto payment gateway notification.
// The key makes repeated deliveries of the
// same event a single row, while Sequence orders the events of one resource.
type GatewayEvent struct {
	DomainID     uuid.UUID `gorm:"type:uuid;primaryKey"`
	EventID      string    `gorm:"size:512;primaryKey"`
	EventType    string    `gorm:"size:128;primaryKey"`
	MerchantID   uuid.UUID `gorm:"type:uuid;not null"`
	EventVersion string    `gorm:"size:16;not null"`
	ResourceType string    `gorm:"size:64;not null;index:idx_gateway_events_resource,priority:1"`
	ResourceID   string    `gorm:"size:255;not null;index:idx_gateway_events_resource,priority:2"`
	Sequence     int64     `gorm:"not null;index:idx_gateway_events_resource,priority:3"`
	Payload      string    `gorm:"type:text;not null"` // exact signed bytes
	ReceivedAt   time.Time `gorm:"not null;index"`
}
