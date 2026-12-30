package bootstrap

import (
	"core/application/usecases"
	"errors"
	"os"
	"regexp"
	"strconv"
	"strings"
)

var publicCaptchaKey = regexp.MustCompile(`^[a-zA-Z0-9_-]{10,128}$`)

func registrationCaptchaFromEnvironment() (usecases.RegistrationCaptcha, error) {
	var policy usecases.RegistrationCaptcha
	key := strings.TrimSpace(os.Getenv("CAPTCHA_SITE_KEY"))
	secret := strings.TrimSpace(os.Getenv("CAPTCHA_SECRET_KEY"))
	env := strings.ToLower(strings.TrimSpace(os.Getenv("ENV")))
	production := env == "production" || env == "prod"
	enabled := production || key != "" || secret != ""
	if raw := strings.TrimSpace(os.Getenv("CAPTCHA_ENABLED")); raw != "" {
		var err error
		enabled, err = strconv.ParseBool(raw)
		if err != nil {
			return policy, errors.New("CAPTCHA_ENABLED must be true or false")
		}
	}
	if !enabled {
		return policy, nil
	}
	if !publicCaptchaKey.MatchString(key) || secret == "" || key == secret {
		return policy, errors.New("registration CAPTCHA requires distinct CAPTCHA_SITE_KEY and CAPTCHA_SECRET_KEY values")
	}
	return usecases.RegistrationCaptcha{Enabled: true, SiteKey: key}, nil
}
