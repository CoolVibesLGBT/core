package repositories

import (
	"core/application/types"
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
	for _, forbidden := range []string{"join locations", "location_point", "latitude", "longitude", "is_online", "distance", "<->"} {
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
