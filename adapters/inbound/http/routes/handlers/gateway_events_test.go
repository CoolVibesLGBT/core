package handlers

import (
	"bytes"
	"context"
	"core/application/usecases"
	"core/models/payment"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gofiber/fiber/v3"
)

type gatewayEventProbe struct {
	saved []payment.GatewayEvent
	err   error
}

func (p *gatewayEventProbe) SaveGatewayEvent(_ context.Context, event payment.GatewayEvent) error {
	if p.err == nil {
		p.saved = append(p.saved, event)
	}
	return p.err
}

func TestGatewayEventRequiresFreshSignature(t *testing.T) {
	const secret = "gw_fixture_secret"
	const body = "{\n \"event_id\":\"pay:payment_succeeded\",\"event_type\":\"payment_succeeded\",\"event_version\":\"v1\",\"merchant_id\":\"0190a000-0000-7000-8000-000000000001\",\"domain_id\":\"0190a000-0000-7000-8000-000000000002\",\"resource_type\":\"payment\",\"resource_id\":\"pay\",\"sequence\":3}\n"
	sign := func(key, timestamp, body string) string {
		mac := hmac.New(sha256.New, []byte(key))
		mac.Write([]byte(timestamp + body))
		return "sha256=" + hex.EncodeToString(mac.Sum(nil))
	}
	at := func(offset time.Duration) string { return strconv.FormatInt(time.Now().Add(offset).Unix(), 10) }
	now := at(0)
	noDomain := strings.Replace(body, "domain_id", "other_id", 1)
	large := strings.Repeat(" ", 256<<10) + body
	for name, tc := range map[string]struct {
		secret, timestamp, signature, body string
		storeErr                           error
		want                               int
	}{
		"valid":            {secret, now, sign(secret, now, body), body, nil, 200},
		"not configured":   {"", now, sign("", now, body), body, nil, 503},
		"storage failure":  {secret, now, sign(secret, now, body), body, errors.New("down"), 503},
		"wrong secret":     {secret, now, sign("other", now, body), body, nil, 400},
		"changed body":     {secret, now, sign(secret, now, body), strings.Replace(body, "3}", "4}", 1), nil, 400},
		"changed time":     {secret, at(time.Second), sign(secret, now, body), body, nil, 400},
		"no signature":     {secret, now, "", body, nil, 400},
		"no prefix":        {secret, now, sign(secret, now, body)[7:], body, nil, 400},
		"old":              {secret, at(-6 * time.Minute), sign(secret, at(-6*time.Minute), body), body, nil, 400},
		"future":           {secret, at(6 * time.Minute), sign(secret, at(6*time.Minute), body), body, nil, 400},
		"no timestamp":     {secret, "", sign(secret, "", body), body, nil, 400},
		"signed non-JSON":  {secret, now, sign(secret, now, "x"), "x", nil, 400},
		"signed no domain": {secret, now, sign(secret, now, noDomain), noDomain, nil, 400},
		"too large":        {secret, now, sign(secret, now, large), large, nil, 413},
	} {
		t.Run(name, func(t *testing.T) {
			probe := &gatewayEventProbe{err: tc.storeErr}
			app := fiber.New()
			app.Post("/", HandleGatewayEvent(usecases.NewGatewayEventService(probe, tc.secret)))
			req := httptest.NewRequest("POST", "/", bytes.NewBufferString(tc.body))
			req.Header.Set("X-Gateway-Timestamp", tc.timestamp)
			req.Header.Set("X-Gateway-Signature", tc.signature)
			req.Header.Set("X-Gateway-Event", "unsigned_header")
			resp, err := app.Test(req)
			if err != nil {
				t.Fatal(err)
			}
			closeHandlerResponse(t, resp)
			if resp.StatusCode != tc.want || (len(probe.saved) == 1) != (tc.want == 200) {
				t.Fatalf("status=%d, want %d, saved=%d", resp.StatusCode, tc.want, len(probe.saved))
			}
			if tc.want == 200 {
				if e := probe.saved[0]; e.EventType != "payment_succeeded" || e.Sequence != 3 || e.ResourceID != "pay" || e.Payload != body {
					t.Fatalf("saved = %+v", e)
				}
			}
		})
	}
}
