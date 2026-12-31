// Package validation holds input checks shared by every layer. It must not
// import other core packages: core/helpers depends on the domain through
// core/models, so the domain can only use helpers that live in a leaf package.
package validation

import "regexp"

var emailPattern = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)

func IsValidEmail(email string) bool {
	return emailPattern.MatchString(email)
}
