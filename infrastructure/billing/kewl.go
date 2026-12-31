package billing

import (
	"bytes"
	"context"
	"core/application/types"
	"core/constants"
	"core/domain/wallet"
	"core/models/payment"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/shopspring/decimal"
)

type Kewl struct {
	options                types.DepositOptions
	domain, merchant       uuid.UUID
	key, secret, returnURL string
	decimals               int
	client                 *http.Client
}

var currencyCode = regexp.MustCompile(`^[A-Z][A-Z0-9]{1,15}$`)
var depositAmount = regexp.MustCompile(`^(0|[1-9][0-9]{0,19})(\.[0-9]{1,2})?$`)
var checkoutPath = regexp.MustCompile(`^/checkout/[A-Za-z0-9_-]+$`)

func gatewayOrigin(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil && raw == "https://"+u.Host
}

// Missing or inconsistent configuration disables issuance, without disabling
// delivery of signed events for previously issued wallets.
func NewKewlFromEnv() *Kewl { return newKewl(false) }

func newKewl(payout bool) *Kewl {
	get := func(name string) string { return strings.TrimSpace(os.Getenv("KEWL_" + name)) }
	if (!payout && get("DEPOSITS_ENABLED") != "true") || (payout && get("WITHDRAWALS_ENABLED") != "true") {
		return nil
	}
	g := &Kewl{key: get("API_KEY"), secret: get("API_SECRET"), client: &http.Client{
		Timeout:       9 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
	g.domain, _ = uuid.Parse(get("DOMAIN_ID"))
	g.merchant, _ = uuid.Parse(get("MERCHANT_ID"))
	o := &g.options
	o.Origin = strings.TrimSuffix(get("BASE_URL"), "/")
	o.Currency = get("CURRENCY")
	o.Units, _ = strconv.ParseInt(get("UNITS_PER_CURRENCY"), 10, 32)
	if !gatewayOrigin(o.Origin) || g.domain == uuid.Nil || g.merchant == uuid.Nil || g.key == "" ||
		g.secret == "" || get("WEBHOOK_SECRET") == "" || (!payout && (!currencyCode.MatchString(o.Currency) || o.Units < 1 || o.Units > 1_000_000_000)) {
		return nil
	}
	if origin := strings.TrimSuffix(get("WEB_ORIGIN"), "/"); !payout && origin != "" {
		if !gatewayOrigin(origin) {
			return nil
		}
		g.returnURL = origin + "/wallet"
	}
	if o.Asset = get("ASSET"); o.Asset != "" {
		var err error
		g.decimals, err = strconv.Atoi(get("DECIMALS"))
		if err != nil || g.decimals < 0 || g.decimals > wallet.MoneyScale {
			return nil
		}
		o.Token = get("TOKEN")
		o.ChainID, err = strconv.ParseInt(get("CHAIN_ID"), 10, 64)
		o.AssetUnits, _ = strconv.ParseInt(get("UNITS_PER_ASSET"), 10, 32)
		if err != nil || !currencyCode.MatchString(o.Asset) || o.ChainID < 0 || o.ChainID > 9007199254740991 ||
			o.AssetUnits < 1 || o.AssetUnits > 1_000_000_000 || len(o.Token) > 128 {
			return nil
		}
	}
	return g
}

func (g *Kewl) Options() types.DepositOptions { return g.options }

type kewlResponse struct {
	Result string `json:"result"`
	Data   struct {
		WalletID  uuid.UUID `json:"wallet_id"`
		PaymentID uuid.UUID `json:"payment_id"`
		OrderID   string    `json:"order_id"`
		UserID    string    `json:"user_id"`
		Amount    string    `json:"amount"`
		Currency  string    `json:"currency"`
		Status    string    `json:"status"`
		Expiry    time.Time `json:"expires_at"`
		URL       string    `json:"checkout_url"`
		ChainID   int64     `json:"chain_id"`
		Chain     string    `json:"chain"`
		Token     string    `json:"token"`
		Symbol    string    `json:"symbol"`
		Address   string    `json:"address"`
	} `json:"data"`
}

func (g *Kewl) post(ctx context.Context, path, key string, fields map[string]any) (kewlResponse, error) {
	var result kewlResponse
	body, err := json.Marshal(fields)
	if err != nil {
		return result, err
	}
	data, status, err := g.signedPost(ctx, path, key, body)
	if err != nil || status < 200 || status >= 300 || json.Unmarshal(data, &result) != nil ||
		result.Result != "ok" || result.Data.WalletID == uuid.Nil {
		return result, constants.ErrBillingUnavailable
	}
	return result, nil
}

func (g *Kewl) signedPost(ctx context.Context, path, key string, body []byte) ([]byte, int, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, g.options.Origin+path, bytes.NewReader(body))
	if err != nil {
		return nil, 0, err
	}
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte(g.secret))
	_, _ = fmt.Fprintf(mac, "POST\n%s\n%s\n", path, ts)
	mac.Write(body)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-API-Key", g.key)
	req.Header.Set("X-API-Secret", g.secret)
	req.Header.Set("X-Gateway-Timestamp", ts)
	req.Header.Set("X-Gateway-Signature", "sha256="+hex.EncodeToString(mac.Sum(nil)))
	req.Header.Set("Idempotency-Key", key)
	return g.execute(req)
}

func (g *Kewl) execute(req *http.Request) ([]byte, int, error) {
	res, err := g.client.Do(req)
	if err != nil {
		return nil, 0, constants.ErrBillingUnavailable
	}
	defer func() { _ = res.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	return data, res.StatusCode, err
}

func (g *Kewl) Create(ctx context.Context, owner uuid.UUID, method, amount, key string) (payment.GatewayDestination, types.DepositResult, error) {
	o := g.options
	customer := uuid.NewSHA1(g.domain, owner[:])
	d := payment.GatewayDestination{UserID: owner, Customer: customer.String(), DomainID: g.domain, MerchantID: g.merchant}
	var out types.DepositResult
	if method == "address" && o.Asset != "" {
		d.ID = uuid.NewSHA1(customer, []byte(fmt.Sprintf("address:%d:%s:%s", o.ChainID, o.Asset, o.Token)))
		res, err := g.post(ctx, "/api/v1/payment/static-address", d.ID.String(), map[string]any{
			"user_id": d.Customer, "product_id": "coolvibes", "chain_id": o.ChainID, "symbol": o.Asset, "token": o.Token,
		})
		if err != nil {
			return d, out, err
		}
		a := res.Data
		if a.UserID != d.Customer || a.ChainID != o.ChainID || a.Symbol != o.Asset ||
			!payment.SameGatewayAddress(a.Token, o.Token) || a.Chain == "" || len(a.Address) < 8 ||
			len(a.Address) > 256 || strings.ContainsAny(a.Address, " \r\n\t") {
			return d, out, constants.ErrBillingUnavailable
		}
		d.WalletID, d.ChainID, d.Currency = a.WalletID, a.ChainID, a.Symbol
		d.Units, d.Decimals = o.AssetUnits, g.decimals
		d.Address, d.Token = a.Address, a.Token
		out.Address, out.Chain = a.Address, a.Chain
		return d, out, nil
	}
	request, err := uuid.Parse(key)
	if method != "checkout" || err != nil || request == uuid.Nil || !depositAmount.MatchString(amount) {
		return d, out, constants.ErrInvalidInput
	}
	d.Amount, err = decimal.NewFromString(amount)
	d.Units, d.Currency = o.Units, o.Currency
	if err != nil || !d.Amount.IsPositive() || wallet.ValidateMoneyRepresentation(d.Amount.Mul(decimal.NewFromInt(d.Units))) != nil {
		return d, out, constants.ErrInvalidInput
	}
	d.ID = uuid.NewSHA1(customer, []byte("checkout:"+request.String()))
	fields := map[string]any{
		"order_id": d.ID.String(), "user_id": d.Customer,
		"amount": d.Amount.String(), "currency": d.Currency, "settlement_policy": "single",
	}
	if g.returnURL != "" {
		fields["success_url"] = g.returnURL
		fields["cancel_url"] = g.returnURL
	}
	res, err := g.post(ctx, "/api/v1/payment/create", d.ID.String(), fields)
	if err != nil {
		return d, out, err
	}
	a := res.Data
	path, ok := strings.CutPrefix(a.URL, o.Origin)
	if !ok || !checkoutPath.MatchString(path) || a.OrderID != d.ID.String() || a.PaymentID == uuid.Nil ||
		a.Currency != d.Currency || a.Amount != d.Amount.String() || !a.Expiry.After(time.Now()) ||
		(a.Status != "pending" && a.Status != "awaiting_payment") {
		return d, out, constants.ErrBillingUnavailable
	}
	d.PaymentID, d.WalletID = &a.PaymentID, a.WalletID
	out.URL, out.ExpiresAt = a.URL, a.Expiry.UTC().Format(time.RFC3339)
	return d, out, nil
}
