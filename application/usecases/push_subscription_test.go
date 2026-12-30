package usecases

import (
	"core/models"
	"encoding/base64"
	"testing"
)

func TestPushSubscriptionRequiresBrowserEndpointAndCompleteKeys(t *testing.T) {
	var sub models.Subscription
	sub.Keys.P256dh = base64.RawURLEncoding.EncodeToString(append([]byte{4}, make([]byte, 64)...))
	sub.Keys.Auth = base64.RawURLEncoding.EncodeToString(make([]byte, 16))
	for endpoint, allowed := range map[string]bool{
		"https://fcm.googleapis.com/fcm/send/token":                true,
		"https://updates.push.services.mozilla.com/wpush/v2/token": true,
		"https://web.push.apple.com/token":                         true,
		"https://wns2.notify.windows.com/w/?token=one":             true,
		"https://user@fcm.googleapis.com/token":                    false,
		"http://fcm.googleapis.com/token":                          false,
		"https://fcm.googleapis.com.example.invalid/token":         false,
		"https://notpush.apple.com/token":                          false,
		"https://localhost/token":                                  false,
		"https://web.push.apple.com:8080/token":                    false,
		"":                                                         false,
	} {
		sub.Endpoint = endpoint
		if ValidPushSubscription(sub) != allowed {
			t.Errorf("unexpected endpoint approval for %q", endpoint)
		}
	}
	sub.Endpoint = "https://web.push.apple.com/token"
	sub.Keys.Auth = ""
	if ValidPushSubscription(sub) {
		t.Fatal("accepted missing auth key")
	}
}
