package repositories

import (
	"context"
	"core/models"
	"core/models/post"
	"encoding/xml"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSitemapOnlyAdvertisesRegisteredFeeds(t *testing.T) {
	base := "https://api.example.org"
	data, err := NewSitemapRepository(nil).GenerateSitemapIndex(base)
	if err != nil {
		t.Fatal(err)
	}
	var index struct {
		Locations []string `xml:"sitemap>loc"`
	}
	if err := xml.Unmarshal([]byte(data), &index); err != nil {
		t.Fatal(err)
	}
	want := []string{base + "/sitemap-news.xml", base + "/sitemap-posts.xml", base + "/sitemap-images.xml", base + "/sitemap-videos.xml"}
	if !slices.Equal(index.Locations, want) {
		t.Fatalf("unexpected feeds: %v", index.Locations)
	}
}

func TestSitemapUsesPublicWebRoutes(t *testing.T) {
	base := "https://example.org/"
	const id = 2113015734824079361
	for _, kind := range []post.PostKind{post.PostKindPost, post.PostKindVideo, post.PostKindNews, post.PostKindStatus} {
		if url := sitemapPostURL(base, kind, id); url != base+"status/2113015734824079361" {
			t.Errorf("%s: %q", kind, url)
		}
	}
	if url := sitemapPostURL(base, post.PostKindPlace, id); url != base+"places/2113015734824079361" {
		t.Errorf("place: %q", url)
	}
	for _, kind := range []post.PostKind{post.PostKindChat, post.PostKindMessage, post.PostKindCheckIn, post.PostKindStory, post.PostKindClassified, "unknown"} {
		if url := sitemapPostURL(base, kind, id); url != "" {
			t.Errorf("%s: %q", kind, url)
		}
	}
	if url := sitemapPostURL(base, post.PostKindPost, 0); url != "" {
		t.Errorf("invalid ID: %q", url)
	}
}

func TestSitemapListsPublishedPlacesWithoutModerationDateIntegration(t *testing.T) {
	db := privatePhotoIntegrationDB(t)
	if err := db.AutoMigrate(&post.Post{}); err != nil {
		t.Fatal(err)
	}
	owner, other := privatePhotoTestUsers(t, db)
	if err := db.Model(&other).Update("privacy_level", "private").Error; err != nil {
		t.Fatal(err)
	}
	kind := string(post.PostKindPlace)
	private := "private"
	slug := "example"
	now := time.Now().UTC()
	root := uuid.New()
	for n := int64(1); n <= 10; n++ {
		item := post.Post{ID: uuid.New(), PublicID: n, AuthorID: owner.ID, Domain: models.CoolVibes, PostKind: post.PostKindPlace,
			ContentableType: &kind, Published: true, Slug: &slug}
		switch n {
		case 1:
			item.ID = root
			item.Slug = nil
		case 2:
			item.Published = false
		case 3:
			item.AuthorID = other.ID
		case 4:
			item.Audience = &private
		case 5:
			item.PostKind = post.PostKindCheckIn
			item.PublishedAt = &now
		case 6:
			item.ParentID = &root
		case 7:
			item.ContentableType = nil
		case 8:
			item.PostKind = post.PostKindPost
			item.ContentableType = nil
		case 9:
			item.DeletedAt.Valid = true
			item.DeletedAt.Time = now
		case 10:
			item.Domain = models.KewlSwap
		}
		if err := db.Create(&item).Error; err != nil {
			t.Fatal(err)
		}
	}
	data, err := NewSitemapRepository(db).GeneratePostSitemap(context.Background(), "https://coolvibes.gay")
	if err != nil {
		t.Fatal(err)
	}
	var feed struct {
		Locations []string `xml:"url>loc"`
	}
	if err := xml.Unmarshal(data, &feed); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(feed.Locations, []string{"https://coolvibes.gay/places/1"}) {
		t.Fatalf("unexpected places %v", feed.Locations)
	}
}
