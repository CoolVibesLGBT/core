package repositories

import (
	"core/models/payment"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
)

func TestGatewayEventStoredOnceIntegration(t *testing.T) {
	db := privatePhotoIntegrationDB(t)
	if err := db.AutoMigrate(&payment.GatewayEvent{}); err != nil {
		t.Fatal(err)
	}
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	event := payment.GatewayEvent{DomainID: uuid.New(), EventID: "pay:payment_succeeded", EventType: "payment_succeeded", MerchantID: uuid.New(), EventVersion: "v1", ResourceType: "payment", ResourceID: "pay", Sequence: 1, Payload: "{}", ReceivedAt: time.Now()}
	var wait sync.WaitGroup
	for range 8 {
		wait.Go(func() {
			if err := repo.SaveGatewayEvent(t.Context(), event); err != nil {
				t.Error(err)
			}
		})
	}
	wait.Wait()
	other := event
	other.DomainID = uuid.New()
	if err := repo.SaveGatewayEvent(t.Context(), other); err != nil {
		t.Fatal(err)
	}
	var count int64
	if err := db.Model(&payment.GatewayEvent{}).Count(&count).Error; err != nil || count != 2 {
		t.Fatalf("stored %d rows, %v", count, err)
	}
}
