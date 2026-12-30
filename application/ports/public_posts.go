package ports

import (
	"core/application/types"

	"github.com/google/uuid"
)

// PublicPostCollectionReader reads a user's liked or saved public posts.
type PublicPostCollectionReader interface {
	FetchPublicUserPostCollection(filters types.Filter, bookmarks bool) ([]types.PublicPost, error)
}

// PublicPostReader is the query-side port used by public post HTTP actions.
// Its result contract is persistence-free: adapters cannot return models.Post,
// models.User or models.Media across this boundary.
type PublicPostReader interface {
	FindPublicPostByIDIncludingUnpublished(id uuid.UUID) (*types.PublicPost, error)
	FetchPublicPostsByKind(filters types.Filter) (types.PublicPostPage, error)
	FindPublicPostByID(id uuid.UUID, viewer *types.Actor) (*types.PublicPost, error)
	FindPublicPostBySlug(filters types.Filter) (*types.PublicPost, error)
	FindPublicPostByPublicID(id int64, viewer *types.Actor) (*types.PublicPost, error)
	FetchPublicTimeline(filters types.Filter) (types.PublicPostPage, error)
	SearchPublicPosts(filters types.Filter) (types.PublicPostPage, error)
	FetchPublicUserPosts(userID uuid.UUID, filters types.Filter) ([]types.PublicPost, error)
	FetchPublicUserPostReplies(filters types.Filter) ([]types.PublicPost, error)
	FetchPublicUserMedia(filters types.Filter) (types.PublicPostMediaPage, error)
	FetchPublicTimelineVibes(filters types.Filter) (types.PublicPostPage, error)
}
