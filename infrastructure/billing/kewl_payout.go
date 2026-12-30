package billing

import (
	"context"
	"core/constants"
	"core/models/payment"
	"encoding/json"
	"net/http"

	"github.com/google/uuid"
)

// Canonical slugs from the Gateway chain registry. The client never selects
// the network or the reserve asset on the outgoing API request.
var payoutChains = map[int64]string{
	0: "bitcoin", 1: "ethereum", 8453: "base", 42161: "arbitrum", 56: "bnbchain",
	130: "unichain", 43114: "avalanche", 88888: "chiliz", 88882: "chiliz-spicy",
	99999999: "solana", 99999998: "tron", 99999997: "tron-testnet",
}

func NewKewlPayoutFromEnv() *Kewl {
	g := newKewl(true)
	if g == nil || g.options.Asset == "" || payoutChains[g.options.ChainID] == "" {
		return nil
	}
	return g
}

func (g *Kewl) WithdrawalConfig() payment.WithdrawalConfig {
	o := g.options
	t := payment.WithdrawalTerms{Chain: payoutChains[o.ChainID], ChainID: o.ChainID, Asset: o.Asset, Token: o.Token, Decimals: g.decimals, Units: o.AssetUnits}
	snapshot, _ := json.Marshal(t)
	t.Quote = uuid.NewSHA1(g.domain, snapshot).String()
	return payment.WithdrawalConfig{Terms: t, DomainID: g.domain, MerchantID: g.merchant}
}

// SyncPayout creates a withdrawal using its durable, owner-scoped key. Once
// bound to a payout ID, reconciliation is strictly read-only.
func (g *Kewl) SyncPayout(ctx context.Context, w payment.GatewayWithdrawal) (payment.PayoutReceipt, bool, error) {
	var r payment.PayoutReceipt
	if w.MerchantID != g.merchant || w.DomainID != g.domain {
		return r, false, constants.ErrBillingUnavailable
	}
	var body []byte
	var status int
	var err error
	if w.PayoutID == nil {
		if w.Terms != g.WithdrawalConfig().Terms {
			return r, false, constants.ErrBillingConflict
		}
		data, errMarshal := json.Marshal(map[string]string{
			"chain": w.Terms.Chain, "symbol": w.Terms.Asset, "token_address": w.Terms.Token,
			"to_address": w.Address, "amount": w.AssetAmount,
		})
		if errMarshal != nil {
			return r, false, errMarshal
		}
		body, status, err = g.signedPost(ctx, "/api/v1/payout/create", w.Key(), data)
	} else {
		req, e := http.NewRequestWithContext(ctx, http.MethodGet, g.options.Origin+"/api/v1/payout/info?payout_id="+w.PayoutID.String(), nil)
		if e != nil {
			return r, false, e
		}
		req.Header.Set("X-API-Key", g.key)
		body, status, err = g.execute(req)
	}
	var out struct {
		Result string                `json:"result"`
		Data   payment.PayoutReceipt `json:"data"`
	}
	if err != nil || json.Unmarshal(body, &out) != nil {
		return r, false, constants.ErrBillingUnavailable
	}
	// A timeout, conflict, retry or malformed reply is not proof of rejection.
	if w.PayoutID == nil && w.Attempts == 1 && out.Result == "error" && (status == 400 || status == 401 || status == 403) {
		return r, true, nil
	}
	r = out.Data
	// The authenticated V1 resource includes domain_id but omits merchant_id.
	if r.MerchantID == uuid.Nil {
		r.MerchantID = g.merchant
	}
	if (status != 200 && status != 201) || out.Result != "ok" || !w.Matches(r) {
		return payment.PayoutReceipt{}, false, constants.ErrBillingUnavailable
	}
	return r, false, nil
}
