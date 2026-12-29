package auth

import (
	"context"
	"core/constants"
	"io"
	"net/http"
	"strings"
	"testing"
)

type captchaTransport func(*http.Request) (*http.Response, error)

func (f captchaTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestRegistrationVerification(t *testing.T) {
	for _, tc := range []struct {
		name, token   string
		status        int
		body          string
		want, failure bool
	}{
		{"empty", "", 0, "", false, false},
		{"application name", constants.APPLICATION_NAME, 0, "", false, false},
		{"oversized", strings.Repeat("a", 8193), 0, "", false, false},
		{"rejected", "proof", 200, `{"success":false}`, false, false},
		{"valid", "proof", 200, `{"success":true}`, true, false},
		{"invalid provider JSON", "proof", 200, "<html>", false, true},
		{"provider failure", "proof", 503, `{"success":true}`, false, true},
		{"oversized response", "proof", 200, strings.Repeat(" ", 65537) + `{"success":true}`, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			client := &http.Client{Transport: captchaTransport(func(r *http.Request) (*http.Response, error) {
				called = true
				if r.Method != "POST" || r.URL.String() != googleRecaptchaVerifyEndpoint || r.FormValue("response") != tc.token || r.FormValue("secret") != "private" {
					t.Fatal("bad verification request")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body))}, nil
			})}
			ok, err := NewGoogleCaptchaVerifier("private", client).VerifyCaptcha(context.Background(), tc.token)
			if called != (tc.status != 0) || ok != tc.want || (err != nil) != tc.failure {
				t.Fatalf("called=%v valid=%v err=%v", called, ok, err)
			}
		})
	}
}
