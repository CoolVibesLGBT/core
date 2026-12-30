package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/stripe/stripe-go/v87"
)

type gross struct {
	PaidInvoices int64 `json:"paid_invoices"`
	AmountMinor  int64 `json:"gross_paid_minor_units"`
}

type totals struct {
	ByCurrency map[stripe.Currency]gross `json:"by_currency"`
	Excluded   int                       `json:"excluded_invoices"`
}

func invoices(ctx context.Context, start, end time.Time) (totals, error) {
	key := os.Getenv("STRIPE_REPORT_KEY")
	monthly, yearly := os.Getenv("STRIPE_MONTHLY_PRICE_ID"), os.Getenv("STRIPE_YEARLY_PRICE_ID")
	if !strings.HasPrefix(key, "rk_live_") || !strings.HasPrefix(monthly, "price_") || !strings.HasPrefix(yearly, "price_") || monthly == yearly {
		return totals{}, errors.New("set a restricted live STRIPE_REPORT_KEY and distinct monthly and yearly Premium price IDs")
	}
	params := &stripe.InvoiceListParams{
		Status:       stripe.String("paid"),
		CreatedRange: &stripe.RangeQueryParams{GreaterThanOrEqual: start.Unix(), LesserThan: end.Unix()},
		ListParams:   stripe.ListParams{Limit: stripe.Int64(100)},
	}
	params.AddExpand("data.payments")
	result := totals{ByCurrency: make(map[stripe.Currency]gross)}
	client := stripe.NewClient(key)
	for inv, err := range client.V1Invoices.List(ctx, params).All(ctx) {
		if err != nil {
			return totals{}, errors.New("could not list Stripe invoices, no partial totals produced")
		}
		if !premiumPayment(inv, monthly, yearly) {
			result.Excluded++
			continue
		}
		total := result.ByCurrency[inv.Currency]
		total.PaidInvoices++
		total.AmountMinor += inv.AmountPaid
		result.ByCurrency[inv.Currency] = total
	}
	return result, nil
}

// A Premium entitlement, a free trial and a manually marked invoice do not
// establish a Stripe payment. Count only fully reconciled Premium invoices.
func premiumPayment(inv *stripe.Invoice, monthly, yearly string) bool {
	if inv == nil || !inv.Livemode || inv.Status != stripe.InvoiceStatusPaid || inv.AmountPaid <= 0 || inv.Currency == "" ||
		inv.Lines == nil || inv.Lines.HasMore || len(inv.Lines.Data) == 0 || inv.Payments == nil || inv.Payments.HasMore {
		return false
	}
	for _, line := range inv.Lines.Data {
		if line == nil || line.Pricing == nil || line.Pricing.PriceDetails == nil || line.Pricing.PriceDetails.Price == nil {
			return false
		}
		price := line.Pricing.PriceDetails.Price.ID
		if price != monthly && price != yearly {
			return false
		}
	}
	remaining := inv.AmountPaid
	for _, payment := range inv.Payments.Data {
		if payment == nil {
			return false
		}
		if payment.Status != "paid" {
			continue
		}
		p := payment.Payment
		if !payment.Livemode || payment.Currency != inv.Currency || payment.AmountPaid <= 0 || payment.AmountPaid > remaining || p == nil {
			return false
		}
		switch p.Type {
		case stripe.InvoicePaymentPaymentTypePaymentIntent:
			if p.PaymentIntent == nil || p.PaymentIntent.ID == "" {
				return false
			}
		case stripe.InvoicePaymentPaymentTypeCharge:
			if p.Charge == nil || p.Charge.ID == "" {
				return false
			}
		default:
			return false
		}
		remaining -= payment.AmountPaid
	}
	return remaining == 0
}
