package handlers

import (
	"context"
	"core/application/types"
	"core/application/usecases"
	"core/constants"
	"core/models"
	"core/models/payment"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
	"github.com/google/uuid"
)

type depositProbe struct {
	saved uuid.UUID
	err   error
}

func (*depositProbe) Options() types.DepositOptions {
	return types.DepositOptions{Currency: "USD", Units: 10}
}
func (*depositProbe) Create(_ context.Context, owner uuid.UUID, method, amount, key string) (payment.GatewayDestination, types.DepositResult, error) {
	d := payment.GatewayDestination{UserID: owner, WalletID: uuid.New()}
	if method != "checkout" || amount != "1.25" || key != "key" {
		return d, types.DepositResult{}, constants.ErrInvalidInput
	}
	return d, types.DepositResult{URL: "https://example.org/checkout/private"}, nil
}
func (p *depositProbe) SaveDestination(_ context.Context, d payment.GatewayDestination) error {
	p.saved = d.UserID
	return p.err
}

func TestGatewayDepositNeedsSessionAndDurableBinding(t *testing.T) {
	probe := &depositProbe{}
	service := usecases.NewPaymentService(nil, nil, nil, nil)
	user := &models.User{ID: uuid.New()}
	app := fiber.New()
	app.All("/", func(c fiber.Ctx) error {
		if c.Get("Authorization") == "fixture" {
			c.Locals("authenticatedUser", user)
		}
		return HandleDeposit(service)(c)
	})
	check := func(method, token string, want int) {
		t.Helper()
		request := httptest.NewRequest(method, "/", strings.NewReader("method=checkout&amount=1.25&idempotency_key=key&user_id="+uuid.NewString()))
		request.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		request.Header.Set("Authorization", token)
		res, err := app.Test(request)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = res.Body.Close() }()
		if res.StatusCode != want || !strings.Contains(res.Header.Get("Cache-Control"), "no-store") {
			t.Fatalf("status %d want %d, headers %v", res.StatusCode, want, res.Header)
		}
	}
	check("POST", "fixture", 503)
	service.WithDeposits(probe, probe)
	check("POST", "", 401)
	check("GET", "fixture", 405)
	if probe.saved != uuid.Nil {
		t.Fatal("unauthenticated deposit")
	}
	probe.err = constants.ErrBillingUnavailable
	check("POST", "fixture", 503)
	probe.err = nil
	check("POST", "fixture", 200)
	if probe.saved != user.ID {
		t.Fatal("used client-supplied owner")
	}
}
