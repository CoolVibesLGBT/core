package bootstrap

import (
	"core/application/ports"
	"core/infrastructure/billing"
	"errors"
	"os"
	"strings"
)

func premiumGatewayFromEnvironment() (ports.PremiumGateway, error) {
	mode := strings.TrimSpace(os.Getenv("STRIPE_MODE"))
	if mode == "" || mode == "off" {
		return nil, nil
	}
	env := strings.ToLower(strings.TrimSpace(os.Getenv("ENV")))
	production := env == "production" || env == "prod"
	if (mode != "test" && mode != "live") || (mode == "live") != production {
		return nil, errors.New("billing requires Stripe test mode outside production and live mode in production")
	}
	return billing.New(billing.Config{
		Live: mode == "live", Key: os.Getenv("STRIPE_SECRET_KEY"),
		SnapshotSecret: os.Getenv("STRIPE_SNAPSHOT_SECRET"), ThinSecret: os.Getenv("STRIPE_THIN_SECRET"),
		WebOrigin: os.Getenv("STRIPE_WEB_ORIGIN"), Monthly: os.Getenv("STRIPE_MONTHLY_PRICE_ID"), Yearly: os.Getenv("STRIPE_YEARLY_PRICE_ID"),
	})
}
