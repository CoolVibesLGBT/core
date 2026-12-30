package repositories

import (
	"bytes"
	"core/helpers"
	"core/models"
	"core/models/payment"
	"errors"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/totp"
)

const guardAddress = "0x1111111111111111111111111111111111111111"

func guardFixture(t *testing.T) (*PaymentRepository, uuid.UUID, payment.WithdrawalConfig) {
	t.Helper()
	db := socialGraphIntegrationDB(t)
	if err := db.AutoMigrate(&payment.GatewayCredit{}, &payment.GatewayEvent{}, &payment.GatewayDestination{}, &payment.GatewayWithdrawal{}); err != nil {
		t.Fatal(err)
	}
	owner, _ := privatePhotoTestUsers(t, db)
	if err := db.Model(&models.User{}).Where("id=?", owner.ID).Updates(map[string]any{"balance": "200", "withdrawable_balance": "90"}).Error; err != nil {
		t.Fatal(err)
	}
	repo := NewPaymentRepository(db, nil, nil, nil, nil)
	return repo, owner.ID, payment.WithdrawalConfig{MerchantID: uuid.New(), DomainID: uuid.New(), Terms: payment.WithdrawalTerms{Chain: "ethereum", ChainID: 1, Asset: "USDT", Token: "0xabc", Decimals: 6, Units: 1, Quote: "active"}}
}

func TestWalletSecurityLifecycleIntegration(t *testing.T) {
	ctx := t.Context()
	repo, owner, cfg := guardFixture(t)
	db := repo.db
	migrateWalletControls(t, db)
	g := testGuard(t)
	repo.SetWalletGuard(g)
	now := time.Now().UTC()
	g.now = func() time.Time { return now }
	hash, err := helpers.HashPasswordArgon2id("only-for-test")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Model(&models.User{}).Where("id=?", owner).Update("password", hash).Error; err != nil {
		t.Fatal(err)
	}
	in := payment.WalletRequest{Amount: "80", Address: guardAddress, Key: uuid.NewString(), Quote: cfg.Terms.Quote, Proof: payment.WalletProof{Session: "fixture"}}
	step := func(op, want string) payment.WalletStep {
		t.Helper()
		in.Operation = op
		result, err := repo.WalletSecurity(ctx, owner, cfg, in)
		if err != nil || result.State != want {
			t.Fatalf("%s: want %s got %s err=%v", op, want, result.State, err)
		}
		if want != "activate" && result.URI != "" {
			t.Fatal("unexpected enrollment key")
		}
		return result
	}
	step("status", "setup")
	in.Password = "wrong"
	step("enroll", "invalid")
	in.Password = "only-for-test"
	u, err := url.Parse(step("enroll", "activate").URI)
	if err != nil {
		t.Fatal(err)
	}
	secret := u.Query().Get("secret")
	var f payment.WalletFactor
	if err := db.Where("user_id=?", owner).Take(&f).Error; err != nil || secret == "" || bytes.Contains(f.Secret, []byte(secret)) {
		t.Fatal("secret not protected")
	}
	code := func() {
		t.Helper()
		v, e := totp.GenerateCode(secret, now)
		if e != nil {
			t.Fatal(e)
		}
		in.Proof.Code = v
	}
	code()
	in.Proof.Session = "different"
	step("activate", "setup")
	in.Proof.Session = "fixture"
	step("activate", "ready")
	step("prepare", "new_address")
	step("register", "invalid") // activation code is consumed
	now = now.Add(30 * time.Second)
	code()
	until := step("register", "waiting").Until
	if until == nil || !until.Equal(now.Add(24*time.Hour)) {
		t.Fatal("delay")
	}
	now = until.Add(-time.Second)
	step("prepare", "waiting")
	now = *until
	in.Amount = "95"
	step("prepare", "funds") // total 200, cash 90
	in.Amount = "80"
	w, err := cfg.NewWithdrawal(owner, in.Address, in.Amount, in.Key, in.Quote)
	if err != nil {
		t.Fatal(err)
	}
	refuse := func(job payment.GatewayWithdrawal, p payment.WalletProof, state string) {
		t.Helper()
		if _, sent, err := repo.ReserveWithdrawal(ctx, job, p); sent || !errors.Is(err, payment.WalletRefusal(state)) {
			t.Fatalf("expected %s, sent=%t error=%v", state, sent, err)
		}
	}
	in.Proof.Challenge = step("prepare", "challenge").Challenge
	code()
	other := in.Proof
	other.Session = "other"
	refuse(w, other, "expired")
	changed, _ := cfg.NewWithdrawal(owner, in.Address, "1", in.Key, in.Quote)
	refuse(changed, in.Proof, "expired")
	now = now.Add(3 * time.Minute)
	refuse(w, in.Proof, "expired")
	in.Proof.Challenge = step("prepare", "challenge").Challenge
	code()
	job, created, err := repo.ReserveWithdrawal(ctx, w, in.Proof)
	if err != nil || !created {
		t.Fatal("reserve", err)
	}
	if _, created, err := repo.ReserveWithdrawal(ctx, w, in.Proof); created || err != nil {
		t.Fatal("duplicate reservation", err)
	}
	if got := step("status", "ready").Remaining.String(); got != "20" {
		t.Fatalf("remaining %s", got)
	}
	in.Amount = "21"
	step("prepare", "limit")
	var user models.User
	if err := db.First(&user, "id=?", owner).Error; err != nil || user.Balance.String() != "120" || user.WithdrawableBalance.String() != "10" {
		t.Fatal("incorrect split", err)
	}
	sent := 0
	if err := repo.DispatchPayout(ctx, job, func() { sent++ }); err != nil || sent != 1 {
		t.Fatalf("authorized withdrawal should reach gateway: sent=%d err=%v", sent, err)
	}
	// Gateway declined the first request before accepting a payout.
	for range 2 {
		rejected, err := repo.RecordWithdrawal(ctx, job, payment.PayoutReceipt{}, true)
		if err != nil || rejected.Status != payment.WithdrawalRejected || rejected.ReturnID == nil {
			t.Fatalf("gateway refusal: %v", err)
		}
	}
	var restored models.User
	if err := db.First(&restored, "id=?", owner).Error; err != nil || restored.Balance.String() != "200" || restored.WithdrawableBalance.String() != "90" {
		t.Fatal("gateway refusal did not restore the hold exactly once", err)
	}
	if err := repo.DispatchPayout(ctx, job, func() { t.Fatal("stale dispatch") }); err == nil {
		t.Fatal("stale job")
	}
	now = now.Add(24 * time.Hour)
	if got := step("status", "ready").Remaining.String(); got != "100" {
		t.Fatalf("rolling limit %s", got)
	}
	in.Amount = "1"
	in.Key = uuid.NewString()
	in.Proof.Challenge = step("prepare", "challenge").Challenge
	in.Proof.Code = "bad"
	next, _ := cfg.NewWithdrawal(owner, in.Address, in.Amount, in.Key, in.Quote)
	for range 4 {
		refuse(next, in.Proof, "invalid")
	}
	refuse(next, in.Proof, "locked")
	step("status", "locked")
	now = now.Add(16 * time.Minute)
	step("status", "ready")
	for _, kind := range []string{"new_address", "factor_enabled", "unusual_volume", "daily_limit", "factor_locked"} {
		var count int64
		if err := db.Model(&payment.WalletAlert{}).Where("kind=?", kind).Count(&count).Error; err != nil || count != 1 {
			t.Fatalf("%s count=%d err=%v", kind, count, err)
		}
	}
}
