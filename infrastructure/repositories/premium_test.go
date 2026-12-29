package repositories

import (
	"context"
	"core/application/ports"
	"core/application/types"
	"core/application/usecases"
	"core/constants"
	"core/models"
	"core/models/payment"
	"errors"
	"testing"

	"github.com/google/uuid"
)

type subscriptionFixture struct {
	state    ports.SubscriptionState
	err      error
	customer string
}

func (g *subscriptionFixture) Live() bool { return false }
func (g *subscriptionFixture) CreateCustomer(context.Context, uuid.UUID) (string, error) {
	return g.customer, nil
}
func (g *subscriptionFixture) Checkout(_ context.Context, a *payment.PremiumAccount, plan string) (string, error) {
	a.SessionID = "cs_" + plan
	return "checkout", nil
}
func (g *subscriptionFixture) Portal(_ context.Context, id string) (string, error) {
	return "portal/" + id, nil
}
func (g *subscriptionFixture) Subscriptions(context.Context, string) (ports.SubscriptionState, error) {
	return g.state, g.err
}
func (g *subscriptionFixture) EventCustomer(context.Context, bool, []byte, string) (string, error) {
	return g.customer, nil
}

func TestPremiumLifecycleIntegration(t *testing.T) {
	db := privatePhotoIntegrationDB(t)
	if err := db.AutoMigrate(&payment.PremiumAccount{}); err != nil {
		t.Fatal(err)
	}
	owner, peer := privatePhotoTestUsers(t, db)
	ctx := context.Background()
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	g := &subscriptionFixture{customer: "cus_a"}
	s := usecases.NewPaymentService(repo, nil, nil, nil).WithPremiumGateway(g)
	check := func(id uuid.UUID, active, manage bool) {
		t.Helper()
		a, err := repo.PremiumAccount(ctx, id)
		if err != nil || a.UserID != id || a.IsPremium != active || a.Manage != manage {
			t.Fatalf("account=%+v err=%v", a, err)
		}
	}
	if link, err := s.PremiumLink(ctx, owner.ID, "monthly"); err != nil || link != "checkout" {
		t.Fatal(link, err)
	}
	check(owner.ID, false, false)
	if _, err := s.PremiumLink(ctx, peer.ID, "yearly"); !errors.Is(err, constants.ErrBillingConflict) {
		t.Fatalf("customer reused: %v", err)
	}
	stale, err := repo.PremiumAccount(ctx, owner.ID)
	if err != nil || stale.SessionID != "cs_monthly" {
		t.Fatal(stale, err)
	}
	g.state = ports.SubscriptionState{Active: true, Manage: true}
	for range 2 {
		if err := s.StripeWebhook(ctx, false, nil, ""); err != nil {
			t.Fatal(err)
		}
		check(owner.ID, true, true)
	}
	if err := repo.SavePremium(ctx, stale); !errors.Is(err, constants.ErrBillingConflict) {
		t.Fatalf("stale response: %v", err)
	}
	if _, err := s.PremiumLink(ctx, owner.ID, "yearly"); !errors.Is(err, constants.ErrBillingConflict) {
		t.Fatalf("duplicate subscription: %v", err)
	}
	if link, err := s.PremiumLink(ctx, owner.ID, "portal"); err != nil || link != "portal/cus_a" {
		t.Fatal(link, err)
	}
	if _, err := s.PremiumLink(ctx, peer.ID, "portal"); !errors.Is(err, constants.ErrBillingConflict) {
		t.Fatal("wrong portal")
	}
	g.err = errors.New("provider down")
	g.state = ports.SubscriptionState{}
	if err := s.StripeWebhook(ctx, true, nil, ""); err == nil {
		t.Fatal("provider outage acknowledged")
	}
	check(owner.ID, true, true)
	g.err = nil
	if err := s.StripeWebhook(ctx, true, nil, ""); err != nil {
		t.Fatal(err)
	}
	check(owner.ID, false, false)
	check(peer.ID, false, false)
	if err := db.Model(&models.User{}).Where("id = ?", owner.ID).Update("is_premium", true).Error; err != nil {
		t.Fatal(err)
	}
	if err := s.StripeWebhook(ctx, false, nil, ""); err != nil {
		t.Fatal(err)
	}
	check(owner.ID, true, false)
}

func (g *subscriptionFixture) StopRenewal(_ context.Context, a payment.PremiumAccount) error {
	if a.CustomerID != g.customer {
		return constants.ErrBillingConflict
	}
	return g.err
}

func TestPremiumDeletionRequiresConfirmedStopIntegration(t *testing.T) {
	db := privatePhotoIntegrationDB(t)
	if err := db.AutoMigrate(&payment.PremiumAccount{}); err != nil {
		t.Fatal(err)
	}
	owner, peer := privatePhotoTestUsers(t, db)
	g := &subscriptionFixture{customer: "cus_delete"}
	users := NewUserRepository(db, nil, nil, nil, nil, WithPremiumGateway(g))
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	ctx := context.Background()
	if err := repo.SavePremium(ctx, payment.PremiumAccount{UserID: owner.ID, CustomerID: g.customer}); err != nil {
		t.Fatal(err)
	}
	g.err = constants.ErrBillingUnavailable
	if err := users.DeleteUser(types.Filter{UserUUID: owner.ID}); !errors.Is(err, g.err) {
		t.Fatalf("unexpected result %v", err)
	}
	if _, err := repo.PremiumAccount(ctx, owner.ID); err != nil {
		t.Fatal(err)
	}
	if err := users.DeleteUser(types.Filter{UserUUID: peer.ID}); err != nil {
		t.Fatal(err)
	}
	g.err = nil
	if err := users.DeleteUser(types.Filter{UserUUID: owner.ID}); err != nil {
		t.Fatal(err)
	}
	if id, err := repo.PremiumOwner(ctx, g.customer); err != nil || id != uuid.Nil {
		t.Fatal(id, err)
	}
}
