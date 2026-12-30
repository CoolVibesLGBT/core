package billing

import (
	"context"
	"core/application/ports"
	"core/constants"
	"core/models/payment"
	"encoding/json"
	"errors"
	"net/url"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"github.com/stripe/stripe-go/v87"
	"github.com/stripe/stripe-go/v87/webhook"
)

type Config struct {
	Key, SnapshotSecret, ThinSecret string
	Monthly, Yearly, WebOrigin      string
	Live                            bool
}

type Gateway struct {
	config Config
	client *stripe.Client
}

var priceID = regexp.MustCompile(`^price_[a-zA-Z0-9]+$`)
var subscriptionID = regexp.MustCompile(`^sub_[a-zA-Z0-9]+$`)

func New(cfg Config) (*Gateway, error) {
	origin, err := url.Parse(cfg.WebOrigin)
	if err != nil || origin.Hostname() == "" || origin.User != nil || origin.RawQuery != "" || origin.Fragment != "" ||
		(origin.Path != "" && origin.Path != "/") || (origin.Scheme != "https" && (cfg.Live || origin.Scheme != "http" || origin.Hostname() != "localhost")) {
		return nil, errors.New("invalid Stripe web return origin")
	}
	cfg.WebOrigin = origin.Scheme + "://" + origin.Host
	mode := "test"
	if cfg.Live {
		mode = "live"
	}
	if (!strings.HasPrefix(cfg.Key, "sk_"+mode+"_") && !strings.HasPrefix(cfg.Key, "rk_"+mode+"_")) ||
		!strings.HasPrefix(cfg.SnapshotSecret, "whsec_") ||
		(cfg.ThinSecret != "" && (!strings.HasPrefix(cfg.ThinSecret, "whsec_") || cfg.ThinSecret == cfg.SnapshotSecret)) ||
		!priceID.MatchString(cfg.Monthly) || !priceID.MatchString(cfg.Yearly) || cfg.Monthly == cfg.Yearly {
		return nil, errors.New("invalid Stripe mode, endpoint secrets or Premium prices")
	}
	return &Gateway{config: cfg, client: stripe.NewClient(cfg.Key)}, nil
}

func (g *Gateway) Live() bool { return g.config.Live }

func (g *Gateway) CreateCustomer(ctx context.Context, owner uuid.UUID) (string, error) {
	params := &stripe.CustomerCreateParams{}
	params.SetIdempotencyKey("cv-customer-" + owner.String())
	customer, err := g.client.V1Customers.Create(ctx, params)
	if err != nil || customer.Livemode != g.Live() || !strings.HasPrefix(customer.ID, "cus_") {
		return "", constants.ErrBillingUnavailable
	}
	return customer.ID, nil
}

func hostedLink(raw, host string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != host || u.User != nil || u.Path == "" {
		return "", constants.ErrBillingUnavailable
	}
	return raw, nil
}

func (g *Gateway) Portal(ctx context.Context, customerID string) (string, error) {
	session, err := g.client.V1BillingPortalSessions.Create(ctx, &stripe.BillingPortalSessionCreateParams{
		Customer: stripe.String(customerID), ReturnURL: stripe.String(g.config.WebOrigin + "/premium"),
	})
	if err != nil || session.Livemode != g.Live() || session.Customer != customerID {
		return "", constants.ErrBillingUnavailable
	}
	return hostedLink(session.URL, "billing.stripe.com")
}

// Reuse an open session. Changing cycles must retire the old payment page
// first, and a completed session must not lead to a second subscription.
func (g *Gateway) previousSession(ctx context.Context, a *payment.PremiumAccount, price string) (string, error) {
	session, err := g.client.V1CheckoutSessions.Retrieve(ctx, a.SessionID, nil)
	if err != nil || session.ID != a.SessionID || !g.ownsSession(session, a.CustomerID) {
		return "", constants.ErrBillingUnavailable
	}
	switch session.Status {
	case "open":
		if a.PriceID == price {
			return hostedLink(session.URL, "checkout.stripe.com")
		}
		expired, err := g.client.V1CheckoutSessions.Expire(ctx, a.SessionID, nil)
		if err != nil || expired.Status != "expired" {
			return "", constants.ErrBillingConflict
		}
	case "complete":
		if session.Subscription == nil {
			return "", constants.ErrBillingConflict
		}
		sub, err := g.client.V1Subscriptions.Retrieve(ctx, session.Subscription.ID, nil)
		if err != nil || sub.Customer == nil || sub.Customer.ID != a.CustomerID || sub.Livemode != g.Live() ||
			(sub.Status != "canceled" && sub.Status != "incomplete_expired") {
			return "", constants.ErrBillingConflict
		}
	case "expired":
	default:
		return "", constants.ErrBillingConflict
	}
	return "", nil
}

func (g *Gateway) ownsSession(session *stripe.CheckoutSession, customer string) bool {
	return session.Mode == "subscription" && session.Livemode == g.Live() && session.Customer != nil && session.Customer.ID == customer
}

func (g *Gateway) Checkout(ctx context.Context, a *payment.PremiumAccount, plan string) (string, error) {
	id, interval, cents := g.config.Monthly, "month", int64(1199)
	if plan == "yearly" {
		id, interval, cents = g.config.Yearly, "year", 8999
	} else if plan != "monthly" {
		return "", constants.ErrInvalidInput
	}
	// The client sends only a cycle. Refuse misconfigured Prices before
	// redirecting anyone to a different amount, currency or billing period.
	price, err := g.client.V1Prices.Retrieve(ctx, id, nil)
	if err != nil || price.ID != id || !price.Active || price.Livemode != g.Live() || price.Currency != "usd" ||
		price.UnitAmount != cents || price.Recurring == nil || string(price.Recurring.Interval) != interval ||
		price.Recurring.IntervalCount != 1 || price.Recurring.UsageType != "licensed" || price.BillingScheme != "per_unit" {
		return "", constants.ErrBillingUnavailable
	}
	if a.SessionID != "" {
		if link, err := g.previousSession(ctx, a, id); err != nil || link != "" {
			return link, err
		}
	}
	params := &stripe.CheckoutSessionCreateParams{
		Mode: stripe.String("subscription"), Customer: stripe.String(a.CustomerID),
		LineItems:  []*stripe.CheckoutSessionCreateLineItemParams{{Price: stripe.String(id), Quantity: stripe.Int64(1)}},
		SuccessURL: stripe.String(g.config.WebOrigin + "/premium?checkout=return"),
		CancelURL:  stripe.String(g.config.WebOrigin + "/premium"),
	}
	params.SetIdempotencyKey("cv-checkout-" + a.CustomerID + "-" + id + "-" + a.SessionID)
	session, err := g.client.V1CheckoutSessions.Create(ctx, params)
	if err != nil || !g.ownsSession(session, a.CustomerID) || session.Status != "open" || !strings.HasPrefix(session.ID, "cs_") {
		return "", constants.ErrBillingUnavailable
	}
	a.SessionID, a.PriceID = session.ID, id
	return hostedLink(session.URL, "checkout.stripe.com")
}

func (g *Gateway) memberships(ctx context.Context, customer string) ([]*stripe.Subscription, error) {
	list := g.client.V1Subscriptions.List(ctx, &stripe.SubscriptionListParams{Customer: stripe.String(customer), Status: stripe.String("all")})
	if list.Err() != nil || list.Data() == nil {
		return nil, constants.ErrBillingUnavailable
	}
	var result []*stripe.Subscription
	for sub, err := range list.All(ctx) {
		if err != nil || sub == nil || !subscriptionID.MatchString(sub.ID) || sub.Customer == nil || sub.Customer.ID != customer || sub.Livemode != g.Live() || sub.Status == "" {
			return nil, constants.ErrBillingUnavailable
		}
		if sub.Status == "canceled" || sub.Status == "incomplete_expired" {
			continue
		}
		if sub.Items == nil || sub.Items.HasMore || len(sub.Items.Data) == 0 {
			return nil, constants.ErrBillingUnavailable
		}
		for _, line := range sub.Items.Data {
			if line == nil || line.Price == nil || line.Price.ID == "" {
				return nil, constants.ErrBillingUnavailable
			}
			if line.Price.ID != g.config.Monthly && line.Price.ID != g.config.Yearly {
				continue
			}
			result = append(result, sub)
			break
		}
	}
	return result, nil
}

func (g *Gateway) Subscriptions(ctx context.Context, customer string) (ports.SubscriptionState, error) {
	subscriptions, err := g.memberships(ctx, customer)
	state := ports.SubscriptionState{Manage: len(subscriptions) > 0}
	for _, sub := range subscriptions {
		if sub.Status == "active" || sub.Status == "trialing" {
			state.Active = true
		}
	}
	return state, err
}

// Close an outstanding payment page before checking subscriptions, so a
// checkout cannot finish after the owner loses access to the portal.
func (g *Gateway) StopRenewal(ctx context.Context, a payment.PremiumAccount) error {
	if a.Live != g.Live() || a.CustomerID == "" {
		return constants.ErrBillingConflict
	}
	if a.SessionID != "" {
		session, err := g.client.V1CheckoutSessions.Retrieve(ctx, a.SessionID, nil)
		if err != nil || session.ID != a.SessionID || !g.ownsSession(session, a.CustomerID) {
			return constants.ErrBillingUnavailable
		}
		switch session.Status {
		case "open":
			expired, err := g.client.V1CheckoutSessions.Expire(ctx, a.SessionID, nil)
			if err != nil || expired.Status != "expired" {
				return constants.ErrBillingConflict
			}
		case "expired", "complete":
		default:
			return constants.ErrBillingConflict
		}
	}
	subscriptions, err := g.memberships(ctx, a.CustomerID)
	if err != nil {
		return err
	}
	for _, sub := range subscriptions {
		if sub.CancelAtPeriodEnd || sub.CancelAt > 0 {
			continue
		}
		// Checkout issues a single Premium item. Never modify an unrelated bundle.
		if len(sub.Items.Data) != 1 {
			return constants.ErrBillingConflict
		}
		params := &stripe.SubscriptionUpdateParams{CancelAtPeriodEnd: stripe.Bool(true)}
		updated, err := g.client.V1Subscriptions.Update(ctx, sub.ID, params)
		if err != nil || updated.ID != sub.ID || !updated.CancelAtPeriodEnd {
			return constants.ErrBillingUnavailable
		}
	}
	return nil
}

// Verify the unmodified body with the destination's own secret. Never follow
// a URL from the event. For thin events, use the SDK with a subscription ID.
func (g *Gateway) EventCustomer(ctx context.Context, thin bool, body []byte, signature string) (string, error) {
	secret, kind := g.config.SnapshotSecret, "event"
	if thin {
		secret, kind = g.config.ThinSecret, "v2.core.event"
	}
	if secret == "" {
		return "", constants.ErrBillingUnavailable
	}
	if webhook.ValidatePayload(body, signature, secret) != nil {
		return "", constants.ErrInvalidInput
	}
	var event struct {
		ID, Object, Type, Account, Context string
		Livemode                           *bool
		Data                               struct {
			Object struct{ ID, Object, Customer string }
		}
		Related struct{ ID string } `json:"related_object"`
	}
	if json.Unmarshal(body, &event) != nil || event.ID == "" || event.Object != kind || event.Type == "" ||
		event.Account != "" || event.Context != "" || event.Livemode == nil || *event.Livemode != g.Live() {
		return "", constants.ErrInvalidInput
	}
	if thin {
		event.Type = strings.TrimPrefix(event.Type, "v1.")
	}
	switch event.Type {
	case "customer.subscription.created", "customer.subscription.updated", "customer.subscription.deleted",
		"customer.subscription.paused", "customer.subscription.resumed":
	default:
		return "", nil
	}
	if thin {
		if !subscriptionID.MatchString(event.Related.ID) {
			return "", constants.ErrInvalidInput
		}
		sub, err := g.client.V1Subscriptions.Retrieve(ctx, event.Related.ID, nil)
		if err != nil || sub.ID != event.Related.ID || sub.Customer == nil || !strings.HasPrefix(sub.Customer.ID, "cus_") || sub.Livemode != g.Live() {
			return "", constants.ErrBillingUnavailable
		}
		return sub.Customer.ID, nil
	}
	obj := event.Data.Object
	if obj.Object != "subscription" || !subscriptionID.MatchString(obj.ID) || !strings.HasPrefix(obj.Customer, "cus_") {
		return "", constants.ErrInvalidInput
	}
	return obj.Customer, nil
}
