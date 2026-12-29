package repositories

import (
	"core/application/types"
	"core/models/post"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestCheckInSQLUsesSharedLocationAndBlocksBeforePagination(t *testing.T) {
	db := newDryRunTaxonomyDB(t)
	repo := &PostRepository{db: db}
	lat, lng, term, cursor := 41.0, 29.0, "art_100%", int64(44)
	f := types.Filter{AuthUser: &types.Actor{ID: uuid.New()}, PostKind: post.PostKindCheckIn, Latitude: &lat, Longitude: &lng, RadiusMeters: 5000, Search: &term, Cursor: &cursor, Limit: 10}
	var rows []post.Post
	result := repo.postsByKindQuery(f).Find(&rows)
	if result.Error != nil {
		t.Fatal(result.Error)
	}
	sql := result.Statement.SQL.String()
	for _, required := range []string{"ST_DWithin(locations.location_point", "ST_MakePoint(", "4326", "locations.contentable_type", "posts.author_id IN", "privacy_level", "engagee_id", "engager_id", "locations.address", "posts.extras->>'tags'", "public_id <", "ORDER BY public_id DESC"} {
		if !strings.Contains(sql, required) {
			t.Fatalf("missing %s in %s", required, sql)
		}
	}
	if strings.Contains(sql, term) || strings.Contains(sql, "users.location_point") {
		t.Fatal("query uses interpolated text or author position")
	}
	foundPoint, foundPattern := false, false
	args := result.Statement.Vars
	for i, a := range args {
		if a == "%art!_100!%%" {
			foundPattern = true
		}
		if a == lng && i+2 < len(args) && args[i+1] == lat && args[i+2] == 5000 {
			foundPoint = true
		}
	}
	if !foundPoint || !foundPattern {
		t.Fatalf("unexpected parameters: %#v", args)
	}
	f.Search, f.Latitude, f.Longitude, f.RadiusMeters = nil, nil, nil, 0
	result = repo.postsByKindQuery(f).Find(&rows)
	if strings.Contains(result.Statement.SQL.String(), "ST_DWithin") {
		t.Fatal("unfiltered list should not depend on a position")
	}
}
