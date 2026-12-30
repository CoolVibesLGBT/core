package repositories

import (
	"core/constants"
	"core/models/payment"
	"encoding/base64"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
	"gorm.io/gorm"
)

func migrateWalletControls(t *testing.T, db *gorm.DB) {
	t.Helper()
	if err := db.AutoMigrate(&payment.WalletFactor{}, &payment.WalletAddress{}, &payment.WalletAlert{}, &payment.WalletReconciliation{}); err != nil {
		t.Fatal(err)
	}
}

func testGuard(t *testing.T) *WalletGuard {
	t.Helper()
	t.Setenv("KEWL_TOTP_KEY", base64.StdEncoding.EncodeToString([]byte("0123456789abcdef0123456789abcdef")))
	t.Setenv("KEWL_DAILY_LIMIT", "100")
	t.Setenv("KEWL_ADDRESS_DELAY_HOURS", "24")
	g, err := WalletGuardFromEnv()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

func testWalletGuard(t *testing.T, repo *PaymentRepository, owner uuid.UUID, address string, cfg payment.WithdrawalConfig) func(string, string) (payment.WalletProof, error) {
	t.Helper()
	migrateWalletControls(t, repo.db)
	g := testGuard(t)
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	g.now = func() time.Time { return time.Unix(clock.Load(), 0) }
	repo.SetWalletGuard(g)
	secret, err := totp.Generate(totp.GenerateOpts{Issuer: "test", AccountName: "unit"})
	if err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&payment.WalletFactor{UserID: owner, Secret: g.box.Seal(nil, nil, []byte(secret.Secret()), owner[:]), Active: true}).Error; err != nil {
		t.Fatal(err)
	}
	if err := repo.db.Create(&payment.WalletAddress{UserID: owner, Chain: cfg.Terms.Chain, Address: address, ReadyAt: g.now().Add(-time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	var mu sync.Mutex
	proofs := map[string]payment.WalletProof{}
	return func(key, amount string) (payment.WalletProof, error) {
		mu.Lock()
		defer mu.Unlock()
		if proof, ok := proofs[key]; ok {
			return proof, nil
		}
		clock.Add(30)
		proof := payment.WalletProof{Session: "fixture"}
		step, err := repo.WalletSecurity(t.Context(), owner, cfg, payment.WalletRequest{Operation: "prepare", Amount: amount, Address: address, Key: key, Quote: cfg.Terms.Quote, Proof: proof})
		if err != nil {
			return proof, err
		}
		if step.State == "funds" {
			return proof, constants.ErrInsufficientBalance
		}
		if step.State != "challenge" {
			return proof, payment.WalletRefusal(step.State)
		}
		proof.Challenge = step.Challenge
		proof.Code, err = totp.GenerateCode(secret.Secret(), g.now())
		proofs[key] = proof
		return proof, err
	}
}
