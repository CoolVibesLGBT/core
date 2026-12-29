package bootstrap

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestRegistrationCaptchaConfiguration(t *testing.T) {
	const key = "public-site-key"
	const secret = "test-server-secret"
	for _, tc := range []struct {
		name, env, flag, key, secret string
		enabled, failure             bool
	}{
		{"local defaults", "development", "", "", "", false, false},
		{"production missing keys", "production", "", "", "", false, true},
		{"explicit verification", "test", "true", key, secret, true, false},
		{"configured verification", "prod", "", key, secret, true, false},
		{"no secret", "prod", "true", key, "", false, true},
		{"mistyped flag", "development", "maybe", key, secret, false, true},
		{"private key as public", "prod", "", secret, secret, false, true},
		{"invalid public key", "prod", "true", "<script>alert(42)</script>", secret, false, true},
		{"disabled", "development", "false", key, secret, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ENV", tc.env)
			t.Setenv("CAPTCHA_ENABLED", tc.flag)
			t.Setenv("CAPTCHA_SITE_KEY", tc.key)
			t.Setenv("CAPTCHA_SECRET_KEY", tc.secret)
			policy, err := registrationCaptchaFromEnvironment()
			if (err != nil) != tc.failure || policy.Enabled != tc.enabled {
				t.Fatalf("expected enabled=%v, failure=%v", tc.enabled, tc.failure)
			}
			data, _ := json.Marshal(policy)
			if strings.Contains(string(data), secret) || strings.Contains(string(data), key) != tc.enabled {
				t.Fatal("unexpected client configuration")
			}
		})
	}
}
