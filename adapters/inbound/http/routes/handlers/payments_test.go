package handlers

import (
	"context"
	"core/application/ports"
	"core/application/usecases"
	"core/constants"
	"core/models"
	"github.com/google/uuid"
	"io"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gofiber/fiber/v3"
)

func TestDisabledStripeWebhooksDoNotAcknowledgeEvents(t *testing.T) {
	for _, handler := range []fiber.Handler{HandleStripeThin(nil), HandleStripeSnapshot(nil)} {
		app := fiber.New()
		app.Post("/", handler)
		response, err := app.Test(httptest.NewRequest(fiber.MethodPost, "/", nil))
		if err != nil {
			t.Fatalf("app.Test() error = %v", err)
		}
		defer func() { _ = response.Body.Close() }()
		if response.StatusCode != fiber.StatusServiceUnavailable {
			t.Fatalf("status = %d, want %d", response.StatusCode, fiber.StatusServiceUnavailable)
		}
	}
}

type webhookProbe struct {
	ports.PremiumGateway
	result          error
	thin            bool
	body, signature string
}

func (p *webhookProbe) EventCustomer(_ context.Context, thin bool, body []byte, signature string) (string, error) {
	p.thin, p.body, p.signature = thin, string(body), signature
	return "", p.result
}

func TestStripeWebhookTransport(t *testing.T) {
	const payload = "{\n  \"event\": true\n}\n"
	for _, tc := range []struct {
		thin bool
		err  error
		want int
	}{
		{false, nil, 200}, {true, constants.ErrInvalidInput, 400}, {false, constants.ErrBillingConflict, 503},
	} {
		probe := &webhookProbe{result: tc.err}
		service := usecases.NewPaymentService(nil, nil, nil, nil).WithPremiumGateway(probe)
		app := fiber.New()
		if tc.thin {
			app.Post("/", HandleStripeThin(service))
		} else {
			app.Post("/", HandleStripeSnapshot(service))
		}
		req := httptest.NewRequest("POST", "/", strings.NewReader(payload))
		req.Header.Set("Stripe-Signature", "fixture-signature")
		resp, err := app.Test(req)
		if err != nil {
			t.Fatal(err)
		}
		closeHandlerResponse(t, resp)
		if resp.StatusCode != tc.want || probe.body != payload || probe.thin != tc.thin || probe.signature != "fixture-signature" {
			t.Fatalf("status=%d received=%+v", resp.StatusCode, probe)
		}
	}
}

func TestPremiumActionsRequireOwnerAndValidConfiguration(t *testing.T) {
	service := usecases.NewPaymentService(nil, nil, nil, nil)
	owner := &models.User{ID: uuid.New()}
	for _, tc := range []struct {
		handler fiber.Handler
		user    *models.User
		plan    string
		want    int
	}{
		{HandlePremiumStatus(service), nil, "", 401},
		{HandlePremiumLink(service), nil, "monthly", 401},
		{HandlePremiumLink(service), owner, "unauthorized-price", 400},
		{HandlePremiumLink(service), owner, "yearly", 503},
		{HandlePremiumStatus(service), owner, "", 200},
	} {
		resp := performMultipartHandlerRequest(t, tc.handler, tc.user, map[string]string{"plan": tc.plan}, nil)
		body, _ := io.ReadAll(resp.Body)
		closeHandlerResponse(t, resp)
		if resp.StatusCode != tc.want || !strings.Contains(resp.Header.Get("Cache-Control"), "no-store") ||
			(tc.want == 200 && !strings.Contains(string(body), `"available":false`)) {
			t.Fatalf("status=%d body=%s", resp.StatusCode, body)
		}
	}
}
