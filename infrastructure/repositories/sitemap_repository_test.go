package repositories

import (
	"core/models/post"
	"encoding/xml"
	"slices"
	"testing"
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
