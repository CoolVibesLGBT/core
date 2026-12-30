package repositories

import (
	"context"
	"core/application/types"
	"core/models"
	"core/models/payment"
	"testing"
	"time"

	"github.com/google/uuid"
	"gorm.io/datatypes"
	"gorm.io/gorm/clause"
)

func TestWalletSettlementsIntegration(t *testing.T) {
	db := socialGraphIntegrationDB(t)
	if err := db.AutoMigrate(&payment.GatewayCredit{}, &payment.GatewayWithdrawal{}); err != nil {
		t.Fatal(err)
	}
	owner, peer := privatePhotoTestUsers(t, db)
	const balance = "9876543210.012345678912345678"
	if err := db.Model(&models.User{}).Where("id = ?", owner.ID).Update("balance", balance).Error; err != nil {
		t.Fatal(err)
	}
	when := time.Now().UTC().Truncate(time.Microsecond)
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	expected := make(map[uuid.UUID]bool)
	for _, tc := range []struct {
		kind          models.EngagementKind
		from, to      uuid.UUID
		prefix        string
		settled, show bool
	}{
		{models.EngagementKindTip, owner.ID, peer.ID, "tip:", true, true},
		{models.EngagementKindTip, peer.ID, owner.ID, "tip:", true, true},
		{models.EngagementKindGift, owner.ID, peer.ID, "broadcast-gift:", true, true},
		{models.EngagementKindReferral, peer.ID, owner.ID, "referral:", true, true},
		{models.EngagementKindReferral, owner.ID, peer.ID, "referral:", true, false},
		{models.EngagementKindTip, peer.ID, owner.ID, "tip:", false, false},
		{models.EngagementKindGift, peer.ID, owner.ID, "other:", true, false},
		{models.EngagementKindTip, peer.ID, uuid.New(), "tip:", true, false},
		{models.EngagementKindView, peer.ID, owner.ID, "view:", true, false},
	} {
		key := tc.prefix + uuid.NewString()
		details := datatypes.JSON(`{"amount":"0.000000000000000001"}`)
		if tc.settled {
			details = datatypes.JSON(`{"amount":"0.000000000000000001","resulting_balance":"1"}`)
		}
		item := models.EngagementDetail{ID: uuid.New(), EngagementID: uuid.New(), Kind: tc.kind, EngagerID: tc.from, EngageeID: tc.to, DedupeKey: &key, Details: details, CreatedAt: when}
		if err := db.Omit(clause.Associations).Create(&item).Error; err != nil {
			t.Fatal(err)
		}
		if tc.show {
			expected[item.ID] = item.EngageeID == owner.ID
		}
	}
	var cursor *types.MatchListCursor
	for page := 0; page < 2; page++ {
		result, err := repo.Transactions(context.Background(), owner.ID, cursor, 2)
		if err != nil {
			t.Fatal(err)
		}
		if result.Balance.String() != balance || len(result.Entries) != 2 || (result.Next == nil) != (page == 1) {
			t.Fatalf("wrong page %d: %+v", page, result)
		}
		for _, entry := range result.Entries {
			if incoming, ok := expected[entry.ID]; !ok || incoming != entry.Incoming || entry.Amount.String() != "0.000000000000000001" {
				t.Fatalf("unexpected entry %+v", entry)
			}
			delete(expected, entry.ID)
		}
		cursor = result.Next
	}
	if len(expected) != 0 {
		t.Fatalf("missing movements: %v", expected)
	}
}
