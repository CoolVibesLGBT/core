package usecases

import (
	"context"
	"core/constants"
	"core/models/payment"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/google/uuid"
)

// The gateway signs every attempt again, so a retry always has a new timestamp.
const gatewayEventMaxAge = 5 * time.Minute

type GatewayEventStore interface {
	SaveGatewayEvent(ctx context.Context, event payment.GatewayEvent) error
}

// GatewayEventService verifies and records crypto payment gateway
// notifications. Settlement is atomic with event persistence.
type GatewayEventService struct {
	verifyCheckout func(context.Context, payment.GatewayEvent, payment.GatewayReceipt) error
	store          GatewayEventStore
	secret         []byte
	now            func() time.Time
}

func NewGatewayEventService(store GatewayEventStore, secret string) *GatewayEventService {
	return &GatewayEventService{store: store, secret: []byte(strings.TrimSpace(secret)), now: time.Now}
}

func (s *GatewayEventService) WithCheckoutVerification(verify func(context.Context, payment.GatewayEvent, payment.GatewayReceipt) error) {
	s.verifyCheckout = verify
}

// Receive returns ErrInvalidInput for requests the gateway did not sign. Any
// other error asks the gateway to deliver the event again.
func (s *GatewayEventService) Receive(ctx context.Context, body []byte, timestamp, signature string) error {
	if s == nil || s.store == nil || len(s.secret) == 0 {
		return constants.ErrBillingUnavailable
	}
	seconds, err := strconv.ParseInt(timestamp, 10, 64)
	if err != nil {
		return constants.ErrInvalidInput
	}
	now := s.now()
	if sent := time.Unix(seconds, 0); sent.Before(now.Add(-gatewayEventMaxAge)) || sent.After(now.Add(gatewayEventMaxAge)) {
		return constants.ErrInvalidInput
	}
	hexSignature, prefixed := strings.CutPrefix(signature, "sha256=")
	received, err := hex.DecodeString(hexSignature)
	mac := hmac.New(sha256.New, s.secret)
	mac.Write([]byte(timestamp))
	mac.Write(body)
	if !prefixed || err != nil || !hmac.Equal(mac.Sum(nil), received) {
		return constants.ErrInvalidInput
	}

	// Only the body is signed. The X-Gateway-Event headers are not.
	var event struct {
		EventID      string    `json:"event_id"`
		EventType    string    `json:"event_type"`
		EventVersion string    `json:"event_version"`
		MerchantID   uuid.UUID `json:"merchant_id"`
		DomainID     uuid.UUID `json:"domain_id"`
		ResourceType string    `json:"resource_type"`
		ResourceID   string    `json:"resource_id"`
		Sequence     int64     `json:"sequence"`
	}
	if !utf8.Valid(body) || json.Unmarshal(body, &event) != nil || event.DomainID == uuid.Nil || event.EventID == "" || event.EventType == "" ||
		len(event.EventID) > 512 || len(event.EventType) > 128 || len(event.EventVersion) > 16 || len(event.ResourceType) > 64 || len(event.ResourceID) > 255 ||
		strings.ContainsRune(event.EventID+event.EventType+event.EventVersion+event.ResourceType+event.ResourceID, 0) {
		return constants.ErrInvalidInput
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	verified := payment.GatewayEvent{
		DomainID: event.DomainID, EventID: event.EventID, EventType: event.EventType, MerchantID: event.MerchantID,
		EventVersion: event.EventVersion, ResourceType: event.ResourceType, ResourceID: event.ResourceID,
		Sequence: event.Sequence, Payload: string(body), ReceivedAt: now.UTC(),
	}
	if s.verifyCheckout != nil && (event.EventType == "payment_succeeded" || event.EventType == "payment.succeeded.v1") {
		if receipt, ok := verified.Receipt(); ok {
			if err := s.verifyCheckout(ctx, verified, receipt); err != nil {
				return err
			}
		}
	}
	return s.store.SaveGatewayEvent(ctx, verified)
}
