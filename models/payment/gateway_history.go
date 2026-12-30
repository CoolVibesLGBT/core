package payment

import (
	"time"

	"github.com/google/uuid"
)

type PaymentHistory struct {
	ID       uuid.UUID `json:"payment_id"`
	Order    string    `json:"order_id"`
	Customer string    `json:"user_id"`
	Status   string    `json:"status"`
	Amount   string    `json:"amount"`
	Currency string    `json:"currency"`
	PaidAt   string    `json:"paid_at"`
	Outcome  string    `json:"payment_outcome"`
	Expected string    `json:"expected_amount_raw"`
	Matched  string    `json:"matched_amount_raw"`
}

func (p PaymentHistory) PaidExactly() bool {
	return p.Status == "paid" && p.Outcome == "exact" && unsignedRaw.MatchString(p.Expected) && p.Matched == p.Expected
}

type DeliveryHistory struct {
	ID      uuid.UUID `json:"delivery_id"`
	Event   string    `json:"event_id"`
	Kind    string    `json:"event_type"`
	Status  string    `json:"status"`
	Created time.Time `json:"created_at"`
}

type GatewayHistory struct {
	Payments   []PaymentHistory  `json:"payments"`
	Payouts    []PayoutReceipt   `json:"payouts"`
	Deliveries []DeliveryHistory `json:"deliveries"`
	Page       int               `json:"page"`
	Total      *int              `json:"total"`
	Limit      int               `json:"limit"`
}
