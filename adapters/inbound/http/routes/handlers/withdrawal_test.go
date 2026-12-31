package handlers

import (
	"context"
	"core/application/usecases"
	"core/constants"
	"core/models"
	"core/models/payment"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type withdrawalProbe struct {
	cfg  payment.WithdrawalConfig
	held payment.GatewayWithdrawal
	step payment.WalletRequest
	err  error
}

func (p *withdrawalProbe) WithdrawalConfig() payment.WithdrawalConfig { return p.cfg }
func (p *withdrawalProbe) WalletSecurity(_ context.Context, _ uuid.UUID, _ payment.WithdrawalConfig, in payment.WalletRequest) (payment.WalletStep, error) {
	p.step = in
	return payment.WalletStep{State: "ready", DelayHours: 24}, nil
}
func (*withdrawalProbe) DispatchPayout(_ context.Context, _ payment.GatewayWithdrawal, send func()) error {
	send()
	return nil
}
func (p *withdrawalProbe) ReserveWithdrawal(_ context.Context, w payment.GatewayWithdrawal, _ payment.WalletProof) (payment.GatewayWithdrawal, bool, error) {
	if p.err != nil {
		return w, false, p.err
	}
	p.held = w
	return w, true, nil
}
func (*withdrawalProbe) ClaimWithdrawal(context.Context, payment.WithdrawalConfig) (payment.GatewayWithdrawal, bool, error) {
	panic("unexpected background poll")
}
func (p *withdrawalProbe) SyncPayout(_ context.Context, w payment.GatewayWithdrawal) (payment.PayoutReceipt, bool, error) {
	if w.ID != p.held.ID {
		panic("missing hold")
	}
	return payment.PayoutReceipt{Status: "pending"}, false, nil
}
func (*withdrawalProbe) RecordWithdrawal(_ context.Context, w payment.GatewayWithdrawal, r payment.PayoutReceipt, _ bool) (payment.GatewayWithdrawal, error) {
	w.Status = r.Status
	return w, nil
}

func TestWalletSecurityAuthenticatedForm(t *testing.T) {
	p := &withdrawalProbe{}
	service := usecases.NewPaymentService(nil, nil, nil, nil).WithWithdrawals(p, p)
	app := fiber.New()
	app.All("/", func(c fiber.Ctx) error {
		if c.Get("Authorization") != "" {
			c.Locals("authenticatedUser", &models.User{ID: uuid.New()})
		}
		return HandleWalletSecurity(service)(c)
	})
	for _, tc := range []struct {
		method, token string
		status        int
	}{{"POST", "", 401}, {"GET", "fixture", 405}, {"POST", "fixture", 200}} {
		req := httptest.NewRequest(tc.method, "/", strings.NewReader("operation=register&otp=123456&address=destination&amount=2&quote=price&idempotency_key=key"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", tc.token)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		_ = res.Body.Close()
		if res.StatusCode != tc.status || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") || strings.Contains(string(body), "123456") {
			t.Fatalf("response %d", res.StatusCode)
		}
		if tc.status != 200 && p.step.Operation != "" {
			t.Fatal("request reached wallet")
		}
	}
	s := p.step
	if s.Operation != "register" || s.Proof.Code != "123456" || s.Address != "destination" || s.Amount != "2" || s.Key != "key" || s.Quote != "price" || len(s.Proof.Session) != 64 {
		t.Fatal("missing authenticated fields")
	}
}

func TestWithdrawalRequiresAuthenticatedOwnerAndValidQuote(t *testing.T) {
	p := &withdrawalProbe{cfg: payment.WithdrawalConfig{MerchantID: uuid.New(), DomainID: uuid.New(),
		Terms: payment.WithdrawalTerms{Asset: "TOKEN", Chain: "ethereum", ChainID: 1, Decimals: 6, Units: 10, Quote: "test"}}}
	service := usecases.NewPaymentService(nil, nil, nil, nil)
	owner := &models.User{ID: uuid.New()}
	app := fiber.New()
	app.All("/", func(c fiber.Ctx) error {
		if c.Get("Authorization") == "fixture" {
			c.Locals("authenticatedUser", owner)
		}
		return HandleWithdrawal(service)(c)
	})
	const address = "0x1111111111111111111111111111111111111111"
	check := func(method, token, quote string, status int) {
		t.Helper()
		body := "amount=1.5&address=" + address + "&idempotency_key=" + uuid.NewString() + "&quote=" + quote + "&units=1&user_id=" + uuid.NewString()
		req := httptest.NewRequest(method, "/", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("Authorization", token)
		res, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		data, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != status || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") || strings.Contains(string(data), address) {
			t.Fatalf("status %d want %d: %s", res.StatusCode, status, data)
		}
		if status == 200 && (!strings.Contains(string(data), `"amount":"15"`) || !strings.Contains(string(data), `"status":"pending"`)) {
			t.Fatal(string(data))
		}
	}
	check("POST", "fixture", "test", 503)
	service.WithWithdrawals(p, p)
	check("POST", "", "test", 401)
	check("GET", "fixture", "test", 405)
	check("POST", "fixture", "stale", 409)
	p.err = constants.ErrInsufficientBalance
	check("POST", "fixture", "test", 409)
	if p.held.ID != uuid.Nil {
		t.Error("unauthorized hold")
	}
	p.err = nil
	check("POST", "fixture", "test", 200)
	if p.held.UserID != owner.ID || p.held.Terms != p.cfg.Terms {
		t.Fatal("client controlled withdrawal scope")
	}
}
