package user

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestAdultAgeAndQueryCutoffAgreeAtDateBoundaries(t *testing.T) {
	for _, tc := range []struct {
		today, birthday string
		age             int
	}{
		{"2026-02-28", "2008-02-29", 0},
		{"2026-03-01", "2008-02-29", 18},
		{"2024-02-29", "2006-03-01", 0},
		{"2024-02-29", "2006-02-28", 18},
		{"2026-12-29", "2008-12-29", 18},
		{"2026-12-29", "2008-12-30", 0},
		{"2026-01-01", "2000-12-31", 25},
	} {
		t.Run(tc.today+"_"+tc.birthday, func(t *testing.T) {
			now, err := time.Parse(time.DateOnly, tc.today)
			if err != nil {
				t.Fatal(err)
			}
			birth, err := time.Parse(time.DateOnly, tc.birthday)
			if err != nil {
				t.Fatal(err)
			}
			if got := PublicAge(&birth, now); got != tc.age {
				t.Fatalf("age %d, want %d", got, tc.age)
			}
			if actual := !birth.After(LatestAdultBirthDate(now)); actual != (tc.age >= 18) {
				t.Fatal("query and profile disagree")
			}
			_, err = ParseBirthDate(tc.birthday, now)
			if (tc.age == 0 && !errors.Is(err, ErrMinimumAge)) || (tc.age >= 18 && err != nil) {
				t.Fatalf("birth date validation error %v", err)
			}
			zoned := time.Date(birth.Year(), birth.Month(), birth.Day(), 0, 0, 0, 0, time.FixedZone("UTC+3", 10800))
			if PublicAge(&zoned, now) != tc.age {
				t.Fatal("calendar birthday shifted by timezone")
			}
		})
	}
	if !MeetsMinimumAge(nil, time.Now()) || PublicAge(nil, time.Now()) != 0 {
		t.Fatal("undisclosed age must remain undisclosed")
	}
}

func TestPasswordLengthCountsUnicodeAndPreservesSpaces(t *testing.T) {
	for _, length := range []int{7, 8, 128, 129} {
		raw := strings.Repeat("🔑", length)
		err := ValidateNewPassword(raw)
		if (err == nil) != (length >= 8 && length <= 128) {
			t.Errorf("length %d: %v", length, err)
		}
	}
	for _, input := range []string{strings.Repeat(" ", 16), "abcdefgh\xff"} {
		if !errors.Is(ValidateNewPassword(input), ErrNewPasswordLength) {
			t.Error("invalid password accepted")
		}
	}
	if err := ValidateNewPassword(" abcdef "); err != nil {
		t.Errorf("spaces lost: %v", err)
	}
	if changed, err := ValidatePasswordChange("old", " abcdef ", "abcdef"); err == nil || changed {
		t.Error("confirmation must match exactly")
	}
}
