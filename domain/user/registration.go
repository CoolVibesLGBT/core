package user

import (
	"errors"
	"regexp"
	"strings"
	"unicode/utf8"
)

var (
	ErrAdultConsentRequired  = errors.New("adult confirmation and acceptance of the terms are required")
	ErrNewPasswordLength     = errors.New("use a password between 8 and 128 characters")
	ErrInvalidEmail          = errors.New("invalid email")
	ErrDisplayNameRequired   = errors.New("display name is required")
	ErrUsernameRequired      = errors.New("username is required")
	ErrUsernameInvalidFormat = errors.New("username may only contain lowercase letters, digits, and underscores, and must be 3–30 characters")
	ErrUsernameAlreadyExists = errors.New("username already exists")
	ErrEmailAlreadyExists    = errors.New("email already exists")
	emailPattern             = regexp.MustCompile(`^[a-zA-Z0-9._%+\-]+@[a-zA-Z0-9.\-]+\.[a-zA-Z]{2,}$`)
	// nicknamePattern enforces: lowercase letters, digits, underscores only; 3–30 chars.
	nicknamePattern = regexp.MustCompile(`^[a-z0-9_]{3,30}$`)
)

type RegistrationInput struct {
	Name     string // Profile display name.
	Nickname string // Unique username used for sign-in.
	Password string
	Domain   string
	Email    string
}

type Registration struct {
	Name     string // Profile display name.
	Nickname string // Unique, normalized username used for sign-in.
	Password string
	Domain   DomainKind
	Email    string
}

type Credentials struct {
	UserName string
	Password string
}

func ValidateNewPassword(password string) error {
	length := utf8.RuneCountInString(password)
	if !utf8.ValidString(password) || strings.TrimSpace(password) == "" || length < 8 || length > 128 {
		return ErrNewPasswordLength
	}
	return nil
}

func NewRegistration(input RegistrationInput) (Registration, error) {
	email := strings.ToLower(strings.TrimSpace(input.Email))
	if email != "" && !IsValidEmail(email) {
		return Registration{}, ErrInvalidEmail
	}

	domain, err := ParseDomainKind(input.Domain)
	if err != nil {
		return Registration{}, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return Registration{}, ErrDisplayNameRequired
	}
	nickname := strings.ToLower(strings.TrimSpace(input.Nickname))
	if nickname == "" {
		return Registration{}, ErrUsernameRequired
	}
	if !nicknamePattern.MatchString(nickname) {
		return Registration{}, ErrUsernameInvalidFormat
	}

	if err := ValidateNewPassword(input.Password); err != nil {
		return Registration{}, err
	}
	return Registration{
		Name:     name,
		Nickname: nickname,
		Password: input.Password,
		Domain:   domain,
		Email:    email,
	}, nil
}

func NewCredentials(userName, password string) Credentials {
	return Credentials{
		UserName: strings.ToLower(strings.TrimSpace(userName)),
		Password: password,
	}
}

func IsValidEmail(email string) bool {
	return emailPattern.MatchString(email)
}
