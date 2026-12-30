package repositories

import (
	"context"
	"core/application/types"
	"core/constants"
	"core/models"
	"core/models/media"
	"core/models/post"
	modelutils "core/models/utils"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/gorm/clause"
)

func TestVibesPagesOnlyPostsWithPublicVisualMedia(t *testing.T) {
	db := privatePhotoIntegrationDB(t)
	if err := db.AutoMigrate(&post.Post{}); err != nil {
		t.Fatal(err)
	}
	author, _ := privatePhotoTestUsers(t, db)
	createPost := func(publicID int64, mimeType string, publicMedia bool) {
		t.Helper()
		entry := post.Post{ID: uuid.New(), PublicID: publicID, AuthorID: author.ID, PostKind: post.PostKindPost, Domain: models.CoolVibes, Published: true}
		if err := db.Omit(clause.Associations).Create(&entry).Error; err != nil {
			t.Fatal(err)
		}
		if mimeType == "" {
			return
		}
		file := modelutils.FileMetadata{ID: uuid.New(), MimeType: mimeType, URL: "/fixture", StoragePath: "/fixture", Name: "fixture"}
		if err := db.Create(&file).Error; err != nil {
			t.Fatal(err)
		}
		attachment := media.Media{ID: uuid.New(), PublicID: publicID, OwnerID: entry.ID, OwnerType: media.OwnerPost, UserID: author.ID, FileID: file.ID, Role: media.RolePost, IsPublic: publicMedia}
		if err := db.Omit(clause.Associations).Create(&attachment).Error; err != nil {
			t.Fatal(err)
		}
	}

	createPost(100, "image/jpeg", true)
	createPost(101, "video/mp4", true)
	createPost(102, "image/png", false)
	createPost(103, "audio/mp4", true)
	createPost(104, "", false)

	repo := &PostRepository{db: db}
	cursor := int64(101)
	expectedCursor, err := types.NewPublicIDCursor(cursor)
	if err != nil {
		t.Fatal(err)
	}
	first, err := repo.GetTimelineVibes(types.Filter{Limit: 1})
	if err != nil || len(first.Posts) != 1 || first.Posts[0].PublicID != cursor || first.Cursor == nil || *first.Cursor != *expectedCursor {
		t.Fatalf("first Vibes page returned %d posts or an unexpected ID or cursor: %v", len(first.Posts), err)
	}
	next, err := repo.GetTimelineVibes(types.Filter{Cursor: &cursor, Limit: 1})
	if err != nil || len(next.Posts) != 1 || next.Posts[0].PublicID != 100 {
		t.Fatalf("next Vibes page returned %d posts or an unexpected ID: %v", len(next.Posts), err)
	}
}

func TestPublicPostReadsExcludeHiddenPosts(t *testing.T) {
	db := eventRSVPIntegrationDB(t)
	if !db.Migrator().HasTable(&post.Post{}) {
		t.Skip("post schema is not migrated in TEST_DATABASE_URL")
	}
	author := models.User{
		ID: uuid.New(), PublicID: time.Now().UnixNano(), Domain: models.CoolVibes,
		UserName: "hidden-author-" + uuid.NewString(), DisplayName: "Hidden Author", UserRole: constants.UserRoleUser,
	}
	if err := db.Omit(clause.Associations).Create(&author).Error; err != nil {
		t.Fatalf("create author: %v", err)
	}
	hidden := post.Post{
		ID: uuid.New(), PublicID: time.Now().UnixNano() + 1, AuthorID: author.ID,
		PostKind: post.PostKindPost, Domain: models.CoolVibes, Published: false,
	}
	slug := "hidden-" + uuid.NewString()
	hidden.Slug = &slug
	if err := db.Omit(clause.Associations).Create(&hidden).Error; err != nil {
		t.Fatalf("create hidden post: %v", err)
	}
	privateAudience := "private"
	privatePost := post.Post{
		ID: uuid.New(), PublicID: time.Now().UnixNano() + 2, AuthorID: author.ID,
		PostKind: post.PostKindPost, Domain: models.CoolVibes, Published: true, Audience: &privateAudience,
	}
	messageContentType := string(post.PostKindChat)
	chatMessage := post.Post{
		ID: uuid.New(), PublicID: time.Now().UnixNano() + 3, AuthorID: author.ID,
		PostKind: post.PostKindMessage, Domain: models.CoolVibes, Published: true, ContentableType: &messageContentType,
	}
	if err := db.Omit(clause.Associations).Create(&privatePost).Error; err != nil {
		t.Fatalf("create private post: %v", err)
	}
	if err := db.Omit(clause.Associations).Create(&chatMessage).Error; err != nil {
		t.Fatalf("create chat message: %v", err)
	}

	repo := &PostRepository{db: db}
	if _, err := repo.GetPostByPublicID(hidden.PublicID); err == nil {
		t.Fatal("GetPostByPublicID returned a hidden post")
	}
	if _, err := repo.GetPostByID(hidden.ID); err == nil {
		t.Fatal("GetPostByID returned a hidden post")
	}
	if _, err := repo.GetPostBySlug(types.Filter{Slug: &slug}); err == nil {
		t.Fatal("GetPostBySlug returned a hidden post")
	}
	if _, err := repo.GetPostByPublicID(privatePost.PublicID); err == nil {
		t.Fatal("GetPostByPublicID returned a private-audience post")
	}
	if _, err := repo.GetPostByPublicID(chatMessage.PublicID); err == nil {
		t.Fatal("GetPostByPublicID returned a chat message")
	}
	if _, err := repo.FindPostByPublicID(context.Background(), privatePost.PublicID); err == nil {
		t.Fatal("FindPostByPublicID returned a private-audience post")
	}
	if _, err := repo.FindPostByPublicID(context.Background(), chatMessage.PublicID); err == nil {
		t.Fatal("FindPostByPublicID returned a chat message")
	}

	timeline, err := repo.GetTimeline(types.Filter{Limit: 100})
	if err != nil {
		t.Fatalf("GetTimeline() error = %v", err)
	}
	for _, item := range timeline.Posts {
		if item.ID == hidden.ID {
			t.Fatal("timeline contains hidden post")
		}
	}
	byKind, err := repo.GetPostsByKind(types.Filter{PostKind: post.PostKindPost, Limit: 100})
	if err != nil {
		t.Fatalf("GetPostsByKind() error = %v", err)
	}
	for _, item := range byKind.Posts {
		if item.ID == hidden.ID {
			t.Fatal("kind feed contains hidden post")
		}
	}
}
