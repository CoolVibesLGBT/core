package user

import (
	"math"
	"testing"
	"time"
)

func TestNewRegistrationNormalizesAndValidates(t *testing.T) {
	registration, err := NewRegistration(RegistrationInput{
		Name:     "  Ersan  ",
		Nickname: "CoolUser",
		Password: "Secret-123",
		Domain:   "www.coolvibes.app/",
		Email:    "USER@Example.COM",
	})
	if err != nil {
		t.Fatalf("NewRegistration() error = %v", err)
	}

	if registration.Name != "Ersan" {
		t.Fatalf("Name = %q, want %q", registration.Name, "Ersan")
	}
	if registration.Nickname != "cooluser" {
		t.Fatalf("Nickname = %q, want %q", registration.Nickname, "cooluser")
	}
	if registration.Password != "Secret-123" {
		t.Fatalf("Password = %q, want %q", registration.Password, "Secret-123")
	}
	if registration.Domain != CoolVibes {
		t.Fatalf("Domain = %q, want %q", registration.Domain, CoolVibes)
	}
	if registration.Email != "user@example.com" {
		t.Fatalf("Email = %q, want %q", registration.Email, "user@example.com")
	}
}

func TestGetDomainKindTreatsLocalhostAsCoolVibes(t *testing.T) {
	for _, host := range []string{"localhost", "localhost:3000", "127.0.0.1:5173", "[::1]:3000"} {
		if got := GetDomainKind(host); got != CoolVibes {
			t.Fatalf("GetDomainKind(%q) = %q, want %q", host, got, CoolVibes)
		}
	}
}

func TestCredentialsPreservePasswordCase(t *testing.T) {
	credentials := NewCredentials("  CoolUser  ", "SecretPASS")
	if credentials.UserName != "cooluser" {
		t.Fatalf("UserName = %q, want %q", credentials.UserName, "cooluser")
	}
	if credentials.Password != "SecretPASS" {
		t.Fatalf("Password = %q, want %q", credentials.Password, "SecretPASS")
	}
}

func TestProfileValueObjects(t *testing.T) {
	if privacy, ok, err := ParsePrivacyLevel("private"); err != nil || !ok || privacy != PrivacyPrivate {
		t.Fatalf("ParsePrivacyLevel() = %q, %v, %v", privacy, ok, err)
	}
	if _, _, err := ParsePrivacyLevel("invalid"); err != ErrInvalidPrivacyLevel {
		t.Fatalf("invalid privacy error = %v, want %v", err, ErrInvalidPrivacyLevel)
	}

	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	birthDate, err := ParseBirthDate("2000-01-02", now)
	if err != nil {
		t.Fatalf("ParseBirthDate() error = %v", err)
	}
	if birthDate == nil || birthDate.Format("2006-01-02") != "2000-01-02" {
		t.Fatalf("BirthDate = %v", birthDate)
	}
	if _, err := ParseBirthDate("2999-01-02", now); err != ErrFutureBirthDate {
		t.Fatalf("future birth date error = %v, want %v", err, ErrFutureBirthDate)
	}

	if _, err := NewCoordinates(91, 0); err != ErrInvalidLatitude {
		t.Fatalf("invalid latitude error = %v, want %v", err, ErrInvalidLatitude)
	}
	if _, err := NewCoordinates(0, 181); err != ErrInvalidLongitude {
		t.Fatalf("invalid longitude error = %v, want %v", err, ErrInvalidLongitude)
	}
	if _, err := NewCoordinates(math.NaN(), 0); err != ErrInvalidLatitude {
		t.Fatalf("NaN latitude error = %v, want %v", err, ErrInvalidLatitude)
	}
	if _, err := NewCoordinates(0, math.Inf(1)); err != ErrInvalidLongitude {
		t.Fatalf("infinite longitude error = %v, want %v", err, ErrInvalidLongitude)
	}
}

func TestNewRegistrationRejectsInvalidValueObjects(t *testing.T) {
	if _, err := NewRegistration(RegistrationInput{Domain: "coolvibes.app", Email: "not-an-email"}); err != ErrInvalidEmail {
		t.Fatalf("invalid email error = %v, want %v", err, ErrInvalidEmail)
	}

	if _, err := NewRegistration(RegistrationInput{Domain: "unknown.example"}); err != ErrInvalidDomain {
		t.Fatalf("invalid domain error = %v, want %v", err, ErrInvalidDomain)
	}
}

func TestNewRegistrationRequiresDisplayNameAndUsername(t *testing.T) {
	tests := []struct {
		name    string
		input   RegistrationInput
		wantErr error
	}{
		{
			name: "display name",
			input: RegistrationInput{
				Name: " \t ", Nickname: "alice", Domain: "coolvibes.app",
			},
			wantErr: ErrDisplayNameRequired,
		},
		{
			name: "username",
			input: RegistrationInput{
				Name: "Alice", Nickname: " \n ", Domain: "coolvibes.app",
			},
			wantErr: ErrUsernameRequired,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := NewRegistration(test.input); err != test.wantErr {
				t.Fatalf("NewRegistration() error = %v, want %v", err, test.wantErr)
			}
		})
	}
}

func TestNewRegistrationRejectsInvalidNicknameFormat(t *testing.T) {
	invalidNicknames := []struct {
		desc     string
		nickname string
	}{
		{"dot only", "."},
		{"dot in name", "user.name"},
		{"dash in name", "user-name"},
		{"at sign", "@user"},
		{"space", "user name"},
		{"too short (1 char)", "a"},
		{"too short (2 chars)", "ab"},
		// Note: uppercase is normalized to lowercase by NewRegistration before validation,
		// so "UserName" → "username" which is valid. Test truly invalid chars instead.
		{"dollar sign", "user$name"},
		{"special chars", "user!name"},
		{"empty after trim", "   "},
	}

	for _, tc := range invalidNicknames {
		t.Run(tc.desc, func(t *testing.T) {
			_, err := NewRegistration(RegistrationInput{
				Name:     "Test User",
				Nickname: tc.nickname,
				Domain:   "coolvibes.app",
			})
			if err != ErrUsernameRequired && err != ErrUsernameInvalidFormat {
				t.Fatalf("nickname %q: got error %v, want ErrUsernameRequired or ErrUsernameInvalidFormat", tc.nickname, err)
			}
		})
	}
}

func TestNewRegistrationAcceptsValidNicknames(t *testing.T) {
	validNicknames := []string{
		"alice",
		"bob123",
		"cool_user",
		"a1b",
		"user_123_abc",
	}

	for _, nickname := range validNicknames {
		t.Run(nickname, func(t *testing.T) {
			_, err := NewRegistration(RegistrationInput{
				Name:     "Test User",
				Nickname: nickname,
				Password: "Secret-123",
				Domain:   "coolvibes.app",
			})
			if err != nil {
				t.Fatalf("nickname %q: unexpected error %v", nickname, err)
			}
		})
	}
}

func TestPreferenceFlags(t *testing.T) {
	flags, err := PreferenceFlags("").Set(3)
	if err != nil {
		t.Fatalf("Set() error = %v", err)
	}

	ok, err := flags.IsSet(3)
	if err != nil {
		t.Fatalf("IsSet() error = %v", err)
	}
	if !ok {
		t.Fatal("bit 3 was not set")
	}

	flags, err = flags.Unset(3)
	if err != nil {
		t.Fatalf("Unset() error = %v", err)
	}

	ok, err = flags.IsSet(3)
	if err != nil {
		t.Fatalf("IsSet() error = %v", err)
	}
	if ok {
		t.Fatal("bit 3 is still set")
	}
}

func TestEnsureDifferentPublicUsers(t *testing.T) {
	if err := EnsureDifferentPublicUsers(1, 1, InteractionBlock); err == nil {
		t.Fatal("expected self interaction error")
	}

	if err := EnsureDifferentPublicUsers(1, 2, InteractionBlock); err != nil {
		t.Fatalf("EnsureDifferentPublicUsers() error = %v", err)
	}
}

func TestInteractionEngagementPair(t *testing.T) {
	pair, err := InteractionEngagementPair(InteractionLike, true)
	if err != nil {
		t.Fatalf("InteractionEngagementPair() error = %v", err)
	}
	if pair.Given != EngagementLikeGiven || pair.Received != EngagementLikeReceived {
		t.Fatalf("like pair = %+v", pair)
	}

	pair, err = InteractionEngagementPair(InteractionLike, false)
	if err != nil {
		t.Fatalf("InteractionEngagementPair() error = %v", err)
	}
	if pair.Given != EngagementDislikeGiven || pair.Received != EngagementDislikeReceived {
		t.Fatalf("dislike pair = %+v", pair)
	}
}
