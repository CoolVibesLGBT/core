package handlers

import (
	"core/application/types"
	"core/application/usecases"
	"core/models"
	"core/models/post"
	"testing"

	"github.com/google/uuid"
)

func TestCheckInFilterValidation(t *testing.T) {
	actor := &models.User{ID: uuid.New(), PublicID: 42}
	cursor, _ := types.NewPublicIDCursor(123)
	for _, tc := range []struct {
		name           string
		fields         map[string]string
		status, radius int
	}{
		{"all", nil, 200, 0},
		{"valid zero", map[string]string{"longitude": "0", "latitude": "0"}, 200, 25000},
		{"lat only", map[string]string{"latitude": "2"}, 400, 0},
		{"invalid coords", map[string]string{"latitude": "91", "longitude": "40"}, 400, 0},
		{"invalid number", map[string]string{"latitude": "NaN", "longitude": "40"}, 400, 0},
		{"invalid cursor", map[string]string{"cursor": "-20"}, 400, 0},
		{"missing point", map[string]string{"radius_m": "5000"}, 400, 0},
		{"oversized radius", map[string]string{"latitude": "41", "longitude": "29", "radius_m": "100001"}, 400, 0},
		{"negative radius", map[string]string{"latitude": "41", "longitude": "29", "radius_m": "-10"}, 400, 0},
		{"next page", map[string]string{"cursor": *cursor, "limit": "15", "post_kind": "story", "latitude": "41", "longitude": "29", "radius_m": "5000", "q": "  dinner  "}, 200, 5000},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &handlerPostRepo{}
			service := usecases.NewUserService(nil, repo, nil, nil, nil)
			res := performMultipartHandlerRequest(t, HandleFetchCheckIns(service), actor, tc.fields, nil)
			defer closeHandlerResponse(t, res)
			if res.StatusCode != tc.status {
				t.Fatalf("status %d want %d", res.StatusCode, tc.status)
			}
			f := repo.storiesFilter
			if tc.status == 400 {
				if f.AuthUser != nil {
					t.Fatal("invalid request reached database")
				}
				return
			}
			if f.PostKind != post.PostKindCheckIn || f.AuthUser == nil || f.AuthUser.ID != actor.ID || f.RadiusMeters != tc.radius {
				t.Fatalf("bad filters %+v", f)
			}
			if tc.name == "next page" && (f.Cursor == nil || *f.Cursor != 123 || f.Limit != 15 || f.Search == nil || *f.Search != "dinner") {
				t.Fatal("lost cursor or search")
			}
		})
	}
}

func TestCheckInRequiresChosenLocation(t *testing.T) {
	actor := &models.User{ID: uuid.New(), PublicID: 42}
	for _, tc := range []struct {
		name   string
		fields map[string]string
		status int
	}{
		{"empty", nil, 400},
		{"incomplete", map[string]string{"location[lat]": "41"}, 400},
		{"out of bounds", map[string]string{"lat": "41", "lng": "181"}, 400},
		{"conflicting", map[string]string{"lat": "41", "location[lat]": "42", "lng": "29"}, 400},
		{"zero", map[string]string{"location[lat]": "0", "location[lng]": "0"}, 201},
		{"mobile", map[string]string{"lat": "41.00", "lng": "29", "location[lat]": "41", "location[lng]": "29"}, 201},
		{"legacy", map[string]string{"latitude": "-41", "longitude": "29"}, 201},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &handlerPostRepo{}
			res := performMultipartHandlerRequest(t, HandleUserCheckIn(usecases.NewUserService(nil, repo, nil, nil, nil)), actor, tc.fields, nil)
			defer closeHandlerResponse(t, res)
			if res.StatusCode != tc.status || (repo.createContentableType == "checkin") != (tc.status == 201) {
				t.Fatalf("status=%d written=%q", res.StatusCode, repo.createContentableType)
			}
		})
	}
}
