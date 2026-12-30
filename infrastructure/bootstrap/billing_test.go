package bootstrap

import "testing"

func TestPremiumGatewayModes(t *testing.T) {
	for _, tc := range []struct {
		mode, env, key   string
		enabled, invalid bool
	}{
		{"", "test", "", false, false}, {"off", "production", "", false, false},
		{"test", "development", "sk_test_fixture", true, false},
		{"live", "production", "rk_live_fixture", true, false},
		{"test", "production", "sk_test_fixture", false, true},
		{"live", "test", "sk_live_fixture", false, true},
		{"test", "test", "sk_live_fixture", false, true},
		{"test", "test", "", false, true},
	} {
		t.Setenv("ENV", tc.env)
		t.Setenv("STRIPE_MODE", tc.mode)
		t.Setenv("STRIPE_SECRET_KEY", tc.key)
		t.Setenv("STRIPE_WEB_ORIGIN", "https://example.invalid")
		t.Setenv("STRIPE_SNAPSHOT_SECRET", "whsec_snapshot")
		t.Setenv("STRIPE_THIN_SECRET", "")
		t.Setenv("STRIPE_MONTHLY_PRICE_ID", "price_monthly")
		t.Setenv("STRIPE_YEARLY_PRICE_ID", "price_yearly")
		gateway, err := premiumGatewayFromEnvironment()
		if (err != nil) != tc.invalid || (err == nil && (gateway != nil) != tc.enabled) {
			t.Fatalf("mode=%q env=%q err=%v", tc.mode, tc.env, err)
		}
	}
}
