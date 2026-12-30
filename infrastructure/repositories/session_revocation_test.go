package repositories

import (
	"context"
	"core/application/ports"
	"core/models"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestSubscriptionOwnershipAndRotation(t *testing.T) {
	old := models.Subscription{SessionKey: "first", Endpoint: "browser"}
	sameDevice := models.Subscription{SessionKey: "other", Endpoint: "browser"}
	otherDevice := models.Subscription{SessionKey: "second", Endpoint: "phone"}
	incoming := models.Subscription{SessionKey: "first", Endpoint: "new"}
	existing := []models.Subscription{old, otherDevice}
	if got := subscriptionsForEndpoint(existing, incoming, true); !slices.Equal(got, []models.Subscription{otherDevice, incoming}) {
		t.Fatal("rotated endpoints were not replaced")
	}
	if got := subscriptionsForEndpoint(existing, sameDevice, false); !slices.Equal(got, []models.Subscription{otherDevice}) {
		t.Fatal("endpoint retained by previous owner")
	}
	if got := subscriptionsForEndpoint(existing, sameDevice, true); !slices.Equal(got, []models.Subscription{otherDevice, sameDevice}) {
		t.Fatal("new browser session was not stored")
	}
	if got, err := decodePushSubscriptions([]byte("null")); err != nil || len(got) != 0 {
		t.Fatal("legacy null failed")
	}
}

func TestSessionRevocationAndPushOwnershipIntegration(t *testing.T) {
	db := socialGraphIntegrationDB(t)
	if err := db.AutoMigrate(&models.RevokedSession{}); err != nil {
		t.Fatal(err)
	}
	owner, peer := privatePhotoTestUsers(t, db)
	ctx := context.Background()
	users := &UserRepository{db: db}
	system := NewSystemRepository(db)
	identity := ports.SessionIdentity{PublicID: owner.PublicID, UserID: owner.ID, Key: uuid.NewString(), ValidUntil: time.Now().Add(time.Hour)}
	if _, err := users.GetSessionUserByPublicID(ctx, identity); err != nil {
		t.Fatal(err)
	}
	current := models.Subscription{Endpoint: "browser", SessionKey: identity.Key}
	current.Keys.Auth = "auth"
	current.Keys.P256dh = "key"
	other := current
	other.Endpoint = "tablet"
	other.SessionKey = uuid.NewString()
	for _, sub := range []models.Subscription{current, other, current} {
		if err := system.SaveVapidSubscription(ctx, owner.ID, sub); err != nil {
			t.Fatal(err)
		}
	}
	check := func(id uuid.UUID, want ...models.Subscription) {
		t.Helper()
		var user models.User
		if err := db.Select("subscriptions").Take(&user, "id = ?", id).Error; err != nil {
			t.Fatal(err)
		}
		subs, err := decodePushSubscriptions(user.Subscriptions)
		if err != nil || !slices.Equal(want, subs) {
			t.Errorf("device set mismatch, count %d, want %d, err %v", len(subs), len(want), err)
		}
	}
	check(owner.ID, other, current)
	moved := other
	moved.SessionKey = uuid.NewString()
	if err := system.SaveVapidSubscription(ctx, peer.ID, moved); err != nil {
		t.Fatal(err)
	}
	check(owner.ID, current)
	check(peer.ID, moved)
	for i := 0; i < 2; i++ {
		if err := users.RevokeSession(ctx, identity); err != nil {
			t.Fatal(err)
		}
	}
	check(owner.ID)
	check(peer.ID, moved)
	if _, err := users.GetSessionUserByPublicID(ctx, identity); !errors.Is(err, ports.ErrNotFound) {
		t.Fatalf("revoked identity accepted: %v", err)
	}
	if err := system.SaveVapidSubscription(ctx, owner.ID, current); !errors.Is(err, ports.ErrNotFound) {
		t.Fatal("late push restored revoked session")
	}
	identity.Key = other.SessionKey
	if _, err := users.GetSessionUserByPublicID(ctx, identity); err != nil {
		t.Fatalf("other device session lost: %v", err)
	}
}
