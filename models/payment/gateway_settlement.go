package payment

import (
	"core/domain/wallet"
	"encoding/json"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

func SameGatewayAddress(a, b string) bool {
	// Base58 addresses are case-sensitive.
	return a == b || strings.HasPrefix(a, "0x") && strings.HasPrefix(b, "0x") && strings.EqualFold(a, b)
}

var unsignedRaw = regexp.MustCompile(`^[1-9][0-9]{0,37}$`)

// Kewl has two signed formats for a finalized static deposit. Transaction
// notifications carry the unique transfer key in event_id, while the deposit
// outbox has a separate tx_unique_hash. Both refer to the same chain log.
type GatewayReceipt struct {
	WalletID       uuid.UUID `json:"wallet_id"`
	PaymentID      uuid.UUID `json:"payment_id"`
	TransactionID  uuid.UUID `json:"transaction_id"`
	OrderID        string    `json:"order_id"`
	UserID         string    `json:"user_id"`
	Status         string    `json:"status"`
	ResourceStatus string    `json:"resource_status"`
	Outcome        string    `json:"payment_outcome"`
	Amount         string    `json:"amount"`
	Currency       string    `json:"currency"`
	Expected       string    `json:"expected_amount_raw"`
	Matched        string    `json:"matched_amount_raw"`
	Raw            string    `json:"amount_raw"`
	Transfer       string    `json:"tx_unique_hash"`
	ChainID        int64     `json:"chain_id"`
	Token          string    `json:"token"`
	Symbol         string    `json:"symbol"`
	To             string    `json:"to"`
	Decimals       *int      `json:"decimals"`
	Confirmations  uint64    `json:"confirmations"`
	Required       uint64    `json:"confirmations_required"`
}

func (event GatewayEvent) Receipt() (GatewayReceipt, bool) {
	var r GatewayReceipt
	if event.EventVersion != "v1" || event.MerchantID == uuid.Nil ||
		json.Unmarshal([]byte(event.Payload), &r) != nil || r.WalletID == uuid.Nil {
		return r, false
	}
	switch event.EventType {
	case "payment_succeeded", "payment.succeeded.v1":
		if r.PaymentID == uuid.Nil || r.Status != "paid" || r.Outcome != "exact" ||
			!unsignedRaw.MatchString(r.Expected) || r.Matched != r.Expected {
			return r, false
		}
	case "deposit.finalized.v1":
		id, err := uuid.Parse(event.ResourceID)
		if err != nil || id == uuid.Nil || event.ResourceType != "deposit" || r.ResourceStatus != "finalized" ||
			r.Confirmations < r.Required {
			return r, false
		}
		r.TransactionID = id
	case "transaction.detected.v1", "native_transfer", "token_transfer", "internal_transfer", "utxo_transfer", "sol_transfer", "spl_transfer":
		key, ok := strings.CutSuffix(event.EventID, ":"+event.EventType)
		if !ok || r.Status != "confirmed" || r.TransactionID == uuid.Nil || r.To == "" || r.Decimals == nil {
			return r, false
		}
		r.Transfer = key
	default:
		return r, false
	}
	return r, r.Transfer != "" && len(r.Transfer) <= 512 && !strings.ContainsRune(r.Transfer, 0)
}

func (d GatewayDestination) Credit(event GatewayEvent, r GatewayReceipt) (GatewayCredit, bool) {
	var c GatewayCredit
	if d.DomainID != event.DomainID || d.MerchantID != event.MerchantID || d.WalletID != r.WalletID || d.Units <= 0 {
		return c, false
	}
	var amount decimal.Decimal
	if d.PaymentID != nil {
		if r.PaymentID != *d.PaymentID || r.OrderID != d.ID.String() || r.UserID != d.Customer ||
			r.Currency != d.Currency || r.Amount != d.Amount.String() ||
			(event.EventType != "payment_succeeded" && event.EventType != "payment.succeeded.v1") {
			return c, false
		}
		amount = d.Amount
		c.SourceID = r.PaymentID
	} else {
		if r.PaymentID != uuid.Nil || r.TransactionID == uuid.Nil || d.ChainID != r.ChainID ||
			d.Currency != r.Symbol || !SameGatewayAddress(d.Token, r.Token) || !unsignedRaw.MatchString(r.Raw) ||
			d.Decimals < 0 || d.Decimals > wallet.MoneyScale {
			return c, false
		}
		if event.EventType != "deposit.finalized.v1" && (r.UserID != d.Customer ||
			!SameGatewayAddress(d.Address, r.To) || r.Decimals == nil || *r.Decimals != d.Decimals) {
			return c, false
		}
		raw, err := decimal.NewFromString(r.Raw)
		if err != nil {
			return c, false
		}
		amount = raw.Shift(-int32(d.Decimals))
		c.SourceID = r.TransactionID
	}
	c.Amount = amount.Mul(decimal.NewFromInt(d.Units))
	if !c.Amount.IsPositive() || wallet.ValidateMoneyRepresentation(c.Amount) != nil {
		return c, false
	}
	c.ID, c.UserID, c.DestinationID, c.DomainID = uuid.New(), d.UserID, d.ID, d.DomainID
	c.EventID, c.Transfer = event.EventID, r.Transfer
	return c, true
}
