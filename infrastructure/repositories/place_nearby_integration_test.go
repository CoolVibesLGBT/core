package repositories

import (
	"context"
	"core/application/types"
	"core/models"
	"core/models/media"
	"core/models/post"
	"core/models/utils"
	"testing"

	"github.com/google/uuid"
)

func TestGetNearByPlacesUsesStableSpatialCursorIntegration(t *testing.T) {
	database := privatePhotoIntegrationDB(t)
	if err := database.Exec("CREATE EXTENSION IF NOT EXISTS postgis").Error; err != nil {
		t.Fatalf("enable PostGIS for nearby places: %v", err)
	}
	if err := database.AutoMigrate(&post.Post{}, &utils.Location{}, &models.Hashtag{}); err != nil {
		t.Fatal(err)
	}
	// The isolated schema disables relationship migrations. Place cards still
	// preload the many-to-many cluster relation even for uncategorized places.
	if err := database.Exec("CREATE TABLE post_clusters (post_id uuid, cluster_id uuid)").Error; err != nil {
		t.Fatal(err)
	}

	latitude := 41.0082
	longitude := 28.9784
	author, _ := privatePhotoTestUsers(t, database)
	kind := string(post.PostKindPlace)
	// Places 5 and 6 straddle the page boundary at exactly the same distance.
	// Place 7 is farther away despite its higher ID. The nearest row is a draft.
	for _, row := range []struct {
		id        int64
		offset    float64
		published bool
	}{
		{1, 0.001, true}, {2, 0.002, true}, {3, 0.003, true}, {4, 0.004, true},
		{5, 0.005, true}, {6, 0.005, true}, {7, 0.006, true}, {8, 0, false},
	} {
		lat := latitude + row.offset
		place := post.Post{
			ID: uuid.New(), PublicID: row.id, AuthorID: author.ID, Domain: models.CoolVibes,
			PostKind: post.PostKindPlace, ContentableType: &kind, Published: row.published,
			Location: &utils.Location{Latitude: &lat, Longitude: &longitude, LocationPoint: utils.NewLocationPoint(lat, longitude)},
		}
		if row.id == 1 {
			place.Attachments = []*media.Media{
				{PublicID: 101, UserID: author.ID, Role: media.RolePost, IsPublic: true, File: utils.FileMetadata{ID: uuid.New(), URL: "/public.jpg"}},
				{PublicID: 102, UserID: author.ID, Role: media.RolePost, IsPublic: false, File: utils.FileMetadata{ID: uuid.New(), URL: "/private.jpg"}},
			}
		}
		if err := database.Create(&place).Error; err != nil {
			t.Fatalf("create place %d: %v", row.id, err)
		}
	}

	domain := string(models.CoolVibes)
	repo := &PlaceRepository{db: database}
	filters := types.Filter{
		Context:   context.Background(),
		Latitude:  &latitude,
		Longitude: &longitude,
		Domain:    &domain,
		Limit:     5,
	}
	assertPage := func(page []types.PublicPost, wantIDs ...int64) {
		t.Helper()
		if len(page) != len(wantIDs) {
			t.Fatalf("got %d places, want IDs %v", len(page), wantIDs)
		}
		for i, place := range page {
			if int64(place.PublicID) != wantIDs[i] {
				t.Fatalf("place at index %d = %d, want %d", i, place.PublicID, wantIDs[i])
			}
			if place.Location == nil || place.Location.Point == nil {
				t.Fatalf("place %d has no active location: %#v", place.PublicID, place.Location)
			}
			for _, attachment := range place.Attachments {
				if !attachment.IsPublic {
					t.Fatalf("place %d exposed private attachment %v", place.PublicID, attachment.ID)
				}
			}
		}
	}

	firstPage, cursor, err := repo.GetNearByPlaces(filters)
	if err != nil {
		t.Fatalf("first spatial page: %v", err)
	}
	assertPage(firstPage, 1, 2, 3, 4, 6)
	if items := firstPage[0].Attachments; len(items) != 1 || items[0].PublicID != 101 || items[0].File.URL != "/public.jpg" {
		t.Fatalf("expected only the public attachment, got %#v", items)
	}
	if cursor.Next == nil || cursor.Distance == nil {
		t.Fatalf("missing first page cursor: %#v", cursor)
	}

	values, ok := types.DecodePaginationCursor(*cursor.Next)
	if !ok {
		t.Fatalf("decode next cursor %q", *cursor.Next)
	}
	publicID, ok := types.CursorPublicID(values)
	if !ok || publicID != 6 {
		t.Fatalf("cursor should end at place 6: %#v", values)
	}
	distance, ok := types.CursorDistance(values)
	if !ok || distance <= 0 || distance != *cursor.Distance {
		t.Fatalf("expected cursor distance %v, got %#v", *cursor.Distance, values)
	}

	filters.Cursor, filters.Distance = &publicID, &distance
	secondPage, _, err := repo.GetNearByPlaces(filters)
	if err != nil {
		t.Fatalf("second spatial page: %v", err)
	}
	assertPage(secondPage, 5, 7)
}
