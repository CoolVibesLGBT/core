package repositories

import (
	"context"
	"core/application/types"
	domainuser "core/domain/user"
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
)

func TestNearbyUsersLocationQueryIsNarrowIndexableAndStable(t *testing.T) {
	database := newDryRunTaxonomyDB(t)
	repo := &UserRepository{db: database}
	actorID := uuid.New()
	cursor := int64(1234)
	distance := 42.25
	domain := "coolvibes"

	query, err := repo.nearbyUsersLocationQuery(types.Filter{
		AuthUser: &types.Actor{ID: actorID, PublicID: 99},
		Domain:   &domain,
		Cursor:   &cursor,
		Distance: &distance,
		Limit:    12,
	}, 41.0082, 28.9784)
	if err != nil {
		t.Fatalf("nearbyUsersLocationQuery() error = %v", err)
	}

	var rows []nearbyUserRow
	result := query.Find(&rows)
	if result.Error != nil {
		t.Fatalf("scan query error = %v", result.Error)
	}

	sql := strings.ToLower(result.Statement.SQL.String())
	for _, fragment := range []string{
		"join locations as nearby_locations",
		"nearby_locations.deleted_at is null",
		"nearby_locations.location_point is not null",
		"st_snaptogrid(nearby_locations.location_point::geometry, 0.01)::geography) <->",
		"st_setsrid(st_makepoint(",
		"users.id <>",
		"users.id not in",
		"nearby_blocks.kind in",
		"users.privacy_level",
		"users.user_role not in",
		"users.domain",
		"order by (st_snaptogrid(nearby_locations.location_point::geometry, 0.01)::geography) <->",
		"users.hide_nearby = false",
		"not users.hide_online_status",
		"st_y((st_snaptogrid(",
		"st_x((st_snaptogrid(",

		"users.public_id asc",
		"limit",
	} {
		if !strings.Contains(sql, fragment) {
			t.Fatalf("nearby query is missing %q: %s", fragment, result.Statement.SQL.String())
		}
	}
	for _, forbidden := range []string{
		"left join locations as nearby_locations",
		"st_distance",
		"nearby_locations.location_point <->",
		"st_x(nearby_locations.location_point",
		"st_y(nearby_locations.location_point",
		"coalesce",
		"select *",
		"users.balance",
		"users.preferences_flags",
		"users.subscriptions",
		"users.broadcast_info",
	} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("nearby query contains forbidden %q: %s", forbidden, result.Statement.SQL.String())
		}
	}
}

func TestNearbyUsersLocationCursorRequiresExactDistance(t *testing.T) {
	repo := &UserRepository{db: newDryRunTaxonomyDB(t)}
	cursor := int64(10)
	if _, err := repo.nearbyUsersLocationQuery(types.Filter{Cursor: &cursor}, 1, 2); err == nil {
		t.Fatal("expected a location cursor without its database distance to be rejected")
	}
}

func TestNearbyUsersAllDomainsDoesNotCreateLiteralAllPredicate(t *testing.T) {
	database := newDryRunTaxonomyDB(t)
	repo := &UserRepository{db: database}
	all := "all"
	query, err := repo.nearbyUsersLocationQuery(types.Filter{Domain: &all}, 1, 2)
	if err != nil {
		t.Fatalf("nearbyUsersLocationQuery() error = %v", err)
	}
	var rows []nearbyUserRow
	result := query.Find(&rows)
	if result.Error != nil {
		t.Fatalf("scan query error = %v", result.Error)
	}
	if strings.Contains(strings.ToLower(result.Statement.SQL.String()), "users.domain =") {
		t.Fatalf("all domains must not become domain = 'all': %s", result.Statement.SQL.String())
	}
}

func TestNearbyUserJSONIsLosslessAndDoesNotExposePersistenceFields(t *testing.T) {
	payload, err := json.Marshal(types.NearbyUser{
		PublicID:    types.SnowflakeID(9_223_372_036_854_775_000),
		UserName:    "alice",
		DisplayName: "Alice",
		Location:    &types.NearbyLocation{Latitude: 41, Longitude: 29},
	})
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	text := string(payload)
	if !strings.Contains(text, `"public_id":"9223372036854775000"`) {
		t.Fatalf("public id is not a lossless JSON string: %s", text)
	}
	for _, field := range []string{"balance", "preferences_flags", "storage_path", "user_role", "deleted_at"} {
		if strings.Contains(text, field) {
			t.Fatalf("nearby response leaked %q: %s", field, text)
		}
	}
}

func TestGuestDiscoveryNeverUsesOrReturnsCoordinates(t *testing.T) {
	repo := &UserRepository{db: newDryRunTaxonomyDB(t)}
	lat, lng := 41.01, 28.98
	filters := types.Filter{Latitude: &lat, Longitude: &lng, Limit: 10}
	if _, _, ok, err := repo.authenticatedCoordinates(filters); ok || err != nil {
		t.Fatalf("anonymous map center accepted: %v %v", ok, err)
	}
	var rows []nearbyUserRow
	query := repo.nearbyUsersWithoutLocationQuery(filters).Find(&rows)
	sql := strings.ToLower(query.Statement.SQL.String())
	if query.Error != nil || !strings.Contains(sql, "users.public_id asc") {
		t.Fatalf("guest query: %v %s", query.Error, sql)
	}
	for _, forbidden := range []string{"join locations", "location_point", "latitude", "longitude", "is_online", "distance", "<->", "viewer_reaction", "engagement_details"} {
		if strings.Contains(sql, forbidden) {
			t.Fatalf("guest response includes %q: %s", forbidden, sql)
		}
	}
}

func TestAuthenticatedPeopleSearchExcludesBlocksInBothDirections(t *testing.T) {
	repo := &UserRepository{db: newDryRunTaxonomyDB(t)}
	term := "friend"
	query := repo.publicUserSearchProjectionQuery(types.Filter{Search: &term, AuthUser: &types.Actor{ID: uuid.New(), PublicID: 123}}).Find(&[]publicUserProjectionRow{})
	sql := strings.ToLower(query.Statement.SQL.String())
	if query.Error != nil || strings.Count(sql, "users.id not in") != 2 || !strings.Contains(sql, "nearby_blocks.kind") {
		t.Fatalf("search block filters missing: %v %s", query.Error, sql)
	}
}

func TestDiscoveryShowsOnlyViewerProfileReactionIntegration(t *testing.T) {
	db := socialGraphIntegrationDB(t)
	viewer, peer := privatePhotoTestUsers(t, db)
	repo := &UserRepository{db: db}
	engagements := NewEngagementRepository(db)
	ctx := context.Background()
	filters := types.Filter{Context: ctx, AuthUser: &types.Actor{ID: viewer.ID, PublicID: viewer.PublicID}, Search: &peer.UserName}
	var geo bool
	if err := db.Raw("SELECT EXISTS (SELECT 1 FROM pg_extension WHERE extname = 'postgis')").Scan(&geo).Error; err != nil {
		t.Fatal(err)
	}
	if geo {
		if err := db.Exec("ALTER TABLE locations ADD COLUMN location_point geography(Point,4326)").Error; err != nil {
			t.Fatal(err)
		}
		if err := db.Exec("INSERT INTO locations (id, contentable_id, contentable_type, location_point) VALUES (?, ?, 'user', ST_SetSRID(ST_MakePoint(29, 41), 4326)::geography)", uuid.New(), peer.ID).Error; err != nil {
			t.Fatal(err)
		}
	}
	assertReaction := func(want string) {
		t.Helper()
		people, err := repo.SearchPublicUsers(filters)
		if err != nil || len(people) != 1 || people[0].ViewerReaction != want {
			t.Fatalf("search reaction %q: %+v, %v", want, people, err)
		}
		if !geo {
			return
		}
		for _, located := range []bool{false, true} {
			f := filters
			if located {
				lat, lng := 41.1, 29.1
				f.Latitude, f.Longitude = &lat, &lng
			}
			users, distance, err := repo.FetchNearbyUsers(f)
			if err != nil || len(users) != 1 || users[0].ViewerReaction != want || (distance != nil) != located {
				t.Fatalf("nearby reaction %q, located=%v: %+v, %v", want, located, users, err)
			}
		}
	}
	like, _ := domainuser.NewToggleReactionState(true)
	dislike, _ := domainuser.NewToggleReactionState(false)
	if _, err := engagements.ApplyReciprocalUserInteraction(ctx, peer.ID, viewer.ID, like); err != nil {
		t.Fatal(err)
	}
	assertReaction("")
	for _, step := range []struct {
		intent domainuser.InteractionStateIntent
		want   string
	}{{like, "like"}, {dislike, "dislike"}, {dislike, ""}, {like, "like"}, {like, ""}} {
		if _, err := engagements.ApplyReciprocalUserInteraction(ctx, viewer.ID, peer.ID, step.intent); err != nil {
			t.Fatal(err)
		}
		assertReaction(step.want)
	}
}
