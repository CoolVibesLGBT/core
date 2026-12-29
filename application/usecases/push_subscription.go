package usecases

import (
	"core/models"
	"encoding/base64"
	"net/url"
	"strings"
)

// Browser-provided URLs are destinations of outbound requests. Unknown push
// services fall back to the authenticated in-app inbox and foreground polling.
func ValidPushSubscription(subscription models.Subscription) bool {
	endpoint, err := url.Parse(subscription.Endpoint)
	if err != nil || len(subscription.Endpoint) > 4096 || endpoint.Scheme != "https" ||
		endpoint.Host == "" || endpoint.User != nil || endpoint.Fragment != "" ||
		endpoint.Port() != "" || len(endpoint.Path) < 2 {
		return false
	}
	host := strings.ToLower(endpoint.Hostname())
	switch {
	case host == "fcm.googleapis.com", host == "updates.push.services.mozilla.com",
		host == "push.services.mozilla.com", host == "web.push.apple.com",
		strings.HasSuffix(host, ".push.apple.com"), strings.HasSuffix(host, ".notify.windows.com"):
	default:
		return false
	}
	decode := func(encoded string) []byte {
		if len(encoded) > 96 || strings.ContainsAny(encoded, "\r\n") {
			return nil
		}
		raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(encoded, "="))
		if err != nil {
			return nil
		}
		return raw
	}
	key := decode(subscription.Keys.P256dh)
	return len(key) == 65 && key[0] == 4 && len(decode(subscription.Keys.Auth)) == 16
}
