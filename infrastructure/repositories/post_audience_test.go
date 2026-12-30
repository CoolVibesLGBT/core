package repositories

import (
	"context"
	"testing"

	"core/application/ports"
	"core/application/types"
	"core/constants"
	"core/models"
	"core/models/post"
	modelutils "core/models/utils"
	"errors"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm/clause"
)

func TestStoredPostAudience(t *testing.T) {
	for _, level := range []constants.PrivacyLevel{constants.PrivacyPublic, constants.PrivacyFriendsOnly, constants.PrivacyFollowersOnly, constants.PrivacyMutualsOnly, constants.PrivacyPrivate} {
		for _, request := range []string{"", "public", "private", "community", string(level)} {
			want := string(level)
			if request == "private" || request == "community" && level == constants.PrivacyPublic {
				want = request
			}
			got, err := storedPostAudience(level, request)
			if err != nil || got != want {
				t.Errorf("profile=%s request=%s: got %q %v, want %s", level, request, got, err, want)
			}
		}
	}
	if got, _ := storedPostAudience("", "public"); got != "private" {
		t.Fatal("missing privacy must fail closed")
	}
	if _, err := storedPostAudience(constants.PrivacyFriendsOnly, "followers_only"); err == nil {
		t.Fatal("conflicting audiences accepted")
	}
	if _, err := storedPostAudience(constants.PrivacyPublic, "unknown"); err == nil {
		t.Fatal("unknown audience accepted")
	}
}

func TestProfileAndPostPrivacyIntegration(t *testing.T) {
	db := eventRSVPIntegrationDB(t)
	author, member := privatePhotoTestUsers(t, db)
	saved := "public"
	entry := post.Post{ID: uuid.New(), PublicID: 101, AuthorID: author.ID, PostKind: post.PostKindPost, Published: true, Audience: &saved}
	if err := db.Omit(clause.Associations).Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	posts := &PostRepository{db: db}
	profiles := &UserRepository{db: db}
	files := &MediaRepository{db: db}
	check := func(label string, viewer uuid.UUID, profileAllowed, postAllowed bool) {
		t.Helper()
		filter := types.Filter{Context: ctx, Limit: 1}
		if viewer != uuid.Nil {
			filter.AuthUser = &types.Actor{ID: viewer}
			allowed, err := profiles.CanViewUserProfile(ctx, author.ID, viewer)
			if err != nil || allowed != profileAllowed {
				t.Fatalf("%s: profile %v err=%v", label, allowed, err)
			}
		}
		page, err := posts.GetTimeline(filter)
		if err != nil || (len(page.Posts) > 0) != postAllowed {
			t.Fatalf("%s: timeline count=%d err=%v", label, len(page.Posts), err)
		}
		ids, err := postTreeIDs(db, db.Model(&post.Post{}).Where("id = ?", entry.ID), false, viewer)
		if err != nil || (len(ids) > 0) != postAllowed {
			t.Fatalf("%s: detail count=%d err=%v", label, len(ids), err)
		}
		allowed, err := files.CanViewPostMedia(ctx, entry.ID, viewer)
		if err != nil || allowed != postAllowed {
			t.Fatalf("%s: file %v err=%v", label, allowed, err)
		}
	}
	privacy := func(level constants.PrivacyLevel) {
		t.Helper()
		if err := db.Model(&author).Update("privacy_level", level).Error; err != nil {
			t.Fatal(err)
		}
	}
	audience := func(value string) {
		t.Helper()
		if err := db.Model(&entry).Update("audience", value).Error; err != nil {
			t.Fatal(err)
		}
	}
	aggregate := models.Engagement{ID: uuid.New(), ContentableID: author.ID, ContentableType: models.EngagementContentableTypeUser}
	if err := db.Create(&aggregate).Error; err != nil {
		t.Fatal(err)
	}
	relation := func(from, to uuid.UUID, kind models.EngagementKind, details string) {
		t.Helper()
		d := models.EngagementDetail{ID: uuid.New(), EngagementID: aggregate.ID, EngagerID: from, EngageeID: to, Kind: kind, Details: datatypes.JSON(details)}
		if err := db.Omit(clause.Associations).Create(&d).Error; err != nil {
			t.Fatal(err)
		}
	}
	check("public", uuid.Nil, true, true)
	audience("community")
	check("guest", uuid.Nil, true, false)
	check("member", member.ID, true, true)
	audience("public")
	privacy(constants.PrivacyPrivate)
	check("private guest", uuid.Nil, false, false)
	check("private", member.ID, false, false)
	check("owner", author.ID, true, true)
	privacy(constants.PrivacyFollowersOnly)
	check("nonfollower", member.ID, false, false)
	relation(member.ID, author.ID, models.EngagementKindFollowing, "{}")
	check("follower", member.ID, true, true)
	privacy(constants.PrivacyMutualsOnly)
	check("one way", member.ID, false, false)
	relation(author.ID, member.ID, models.EngagementKindFollowing, "{}")
	check("mutual", member.ID, true, true)
	privacy(constants.PrivacyFriendsOnly)
	check("not friends", member.ID, false, false)
	relation(author.ID, member.ID, models.EngagementKindFriendship, `{"status":"accepted"}`)
	check("friends", member.ID, true, true)
	audience("private")
	check("private post", member.ID, true, false)
	check("private post owner", author.ID, true, true)
	audience("friends_only")
	privacy(constants.PrivacyPublic)
	check("opened profile, old post", uuid.Nil, true, false)
	check("still friends", member.ID, true, true)
	relation(author.ID, member.ID, models.EngagementKindBlocking, "{}")
	check("blocked", member.ID, false, false)
}

func TestCheckInProfileVisibilityIntegration(t *testing.T) {
	db := eventRSVPIntegrationDB(t)
	if err := db.AutoMigrate(&modelutils.Location{}); err != nil {
		t.Fatal(err)
	}
	author, viewer := privatePhotoTestUsers(t, db)
	entry := post.Post{ID: uuid.New(), PublicID: 201, AuthorID: author.ID, PostKind: post.PostKindCheckIn, Published: true}
	if err := db.Omit(clause.Associations).Create(&entry).Error; err != nil {
		t.Fatal(err)
	}
	lat, lng := 41.0, 29.0
	point := modelutils.Location{ID: uuid.New(), ContentableType: modelutils.LocationOwnerPost, ContentableID: entry.ID, Latitude: &lat, Longitude: &lng}
	if err := db.Omit(clause.Associations).Create(&point).Error; err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	repo := &PostRepository{db: db}
	profiles := &UserRepository{db: db}
	check := func(member uuid.UUID, want bool) {
		t.Helper()
		filter := types.Filter{Context: ctx, AuthUser: &types.Actor{ID: member}, Limit: 10, PostKind: post.PostKindCheckIn}
		profile, err := profiles.FetchUserProfileForViewer(ctx, author.UserName, member)
		if want && (err != nil || profile == nil) || !want && (!errors.Is(err, ports.ErrNotFound) || profile != nil) {
			t.Fatalf("profile: want=%v err=%v", want, err)
		}
		page, err := repo.FetchPublicPostsByKind(filter)
		if err != nil || (len(page.Posts) != 0) != want {
			t.Fatalf("check-ins: want=%v len=%d err=%v", want, len(page.Posts), err)
		}
		result, err := repo.FindPublicPostByPublicID(entry.PublicID, filter.AuthUser)
		if want {
			if err != nil || result == nil || result.Location == nil || result.Location.Latitude == nil || *result.Location.Latitude != lat {
				t.Fatalf("missing authorized location: %v", err)
			}
		} else if !errors.Is(err, ports.ErrNotFound) || result != nil {
			t.Fatalf("restricted location returned: %v", err)
		}
	}
	check(viewer.ID, true)
	if err := db.Model(&author).Update("privacy_level", constants.PrivacyPrivate).Error; err != nil {
		t.Fatal(err)
	}
	check(viewer.ID, false)
	check(author.ID, true)
}
