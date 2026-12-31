package billing

import (
	"context"
	"core/constants"
	"core/models/payment"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/google/uuid"
)

// Confirm the signed checkout against the authenticated order before booking it.
// Only the domain-scoped order ID is sent. A missing order or timeout asks
// Gateway to retry and never becomes a balance credit.
func (g *Kewl) VerifyCheckout(ctx context.Context, e payment.GatewayEvent, r payment.GatewayReceipt) error {
	id, err := uuid.Parse(r.OrderID)
	if err != nil || id == uuid.Nil || g.domain != e.DomainID || g.merchant != e.MerchantID {
		return constants.ErrBillingConflict
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, g.options.Origin+"/api/v1/payment/info?order_id="+id.String(), nil)
	if err != nil {
		return constants.ErrBillingUnavailable
	}
	req.Header.Set("X-API-Key", g.key)
	body, status, err := g.execute(req)
	var out struct {
		Result string                 `json:"result"`
		Data   payment.PaymentHistory `json:"data"`
	}
	if err != nil || status != 200 || json.Unmarshal(body, &out) != nil || out.Result != "ok" {
		return constants.ErrBillingUnavailable
	}
	p := out.Data
	if !p.PaidExactly() || p.Expected != r.Expected || p.ID != r.PaymentID || p.Order != r.OrderID || p.Customer != r.UserID || p.Currency != r.Currency || p.Amount != r.Amount {
		return constants.ErrBillingConflict
	}
	return nil
}

// History reads never send the signing secret or follow redirects.
func (g *Kewl) History(ctx context.Context, kind string, page int) (payment.GatewayHistory, error) {
	var empty payment.GatewayHistory
	path := map[string]string{"payments": "payment/history", "payouts": "payout/history", "deliveries": "webhook/deliveries"}[kind]
	if path == "" || page < 1 {
		return empty, constants.ErrInvalidInput
	}
	url := fmt.Sprintf("%s/api/v1/%s?page=%d&limit=50", g.options.Origin, path, page)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return empty, constants.ErrBillingUnavailable
	}
	req.Header.Set("X-API-Key", g.key)
	res, err := g.client.Do(req)
	if err != nil {
		return empty, constants.ErrBillingUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	const maxBytes = 2 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxBytes+1))
	var envelope struct {
		Result string                 `json:"result"`
		Data   payment.GatewayHistory `json:"data"`
	}
	if err != nil || res.StatusCode != 200 || len(raw) > maxBytes || json.Unmarshal(raw, &envelope) != nil || envelope.Result != "ok" {
		return empty, constants.ErrBillingUnavailable
	}
	h := envelope.Data
	if h.Page != page || h.Limit != 50 || h.Total == nil || *h.Total < 0 || kind == "payments" && h.Payments == nil || kind == "payouts" && h.Payouts == nil || kind == "deliveries" && h.Deliveries == nil {
		return empty, constants.ErrBillingUnavailable
	}
	for i := range h.Payouts {
		if h.Payouts[i].MerchantID == uuid.Nil {
			h.Payouts[i].MerchantID = g.merchant
		}
	}
	return h, nil
}
