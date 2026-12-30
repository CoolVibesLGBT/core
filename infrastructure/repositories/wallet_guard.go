package repositories

import (
	"context"
	"core/constants"
	"core/domain/wallet"
	"core/helpers"
	"core/models"
	"core/models/payment"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"log"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type WalletGuard struct {
	box   cipher.AEAD
	daily decimal.Decimal
	delay time.Duration
	now   func() time.Time
}

func WalletGuardFromEnv() (*WalletGuard, error) {
	key, err := base64.StdEncoding.DecodeString(strings.TrimSpace(os.Getenv("KEWL_TOTP_KEY")))
	if err != nil || len(key) != 32 {
		return nil, errors.New("KEWL_TOTP_KEY requires a base64 encoded 32-byte key")
	}
	defer clear(key)
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	box, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	raw := strings.TrimSpace(os.Getenv("KEWL_DAILY_LIMIT"))
	if !regexp.MustCompile(`^[0-9]{1,20}(\.[0-9]{1,18})?$`).MatchString(raw) {
		return nil, errors.New("invalid KEWL_DAILY_LIMIT")
	}
	limit, err := decimal.NewFromString(raw)
	if err != nil || wallet.ValidateMoneyRepresentation(limit) != nil || !limit.IsPositive() {
		return nil, errors.New("invalid KEWL_DAILY_LIMIT")
	}
	hours := 24
	if s := strings.TrimSpace(os.Getenv("KEWL_ADDRESS_DELAY_HOURS")); s != "" {
		hours, err = strconv.Atoi(s)
		if err != nil || hours < 1 || hours > 720 {
			return nil, errors.New("KEWL_ADDRESS_DELAY_HOURS must be 1 to 720")
		}
	}
	return &WalletGuard{box: box, daily: limit, delay: time.Duration(hours) * time.Hour, now: time.Now}, nil
}

func (r *PaymentRepository) SetWalletGuard(g *WalletGuard) { r.guard = g }

func walletAlert(tx *gorm.DB, owner uuid.UUID, kind, reference string) error {
	alert := payment.WalletAlert{ID: uuid.New(), Kind: kind, Reference: reference}
	if owner != uuid.Nil {
		alert.UserID = &owner
	}
	// One operator alert per account, reference and kind in each 15-minute window.
	sum := sha256.Sum256([]byte(owner.String() + "|" + kind + "|" + reference + "|" + time.Now().UTC().Truncate(15*time.Minute).String()))
	key := hex.EncodeToString(sum[:])
	alert.Dedup = &key
	result := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&alert)
	if result.Error == nil && result.RowsAffected == 1 {
		log.Printf("wallet_alert kind=%s id=%s", kind, alert.ID)
	}
	return result.Error
}

// Dispatch only current, authorized cash holds. Gateway applies its outbound
// policy at creation. Do not hold a database transaction across the HTTP call.
func (r *PaymentRepository) DispatchPayout(ctx context.Context, job payment.GatewayWithdrawal, send func()) error {
	if r.guard == nil {
		return constants.ErrBillingUnavailable
	}
	var count int64
	err := r.db.WithContext(ctx).Model(&payment.GatewayWithdrawal{}).
		Where("id = ? AND attempts = ? AND cash_reserved AND next_check_at IS NOT NULL AND payout_id IS NULL AND return_id IS NULL", job.ID, job.Attempts).
		Count(&count).Error
	if err != nil {
		return err
	}
	if count != 1 {
		return constants.ErrBillingUnavailable
	}
	send()
	return nil
}

func normalizedDestination(address string) string {
	if strings.HasPrefix(address, "0x") {
		return strings.ToLower(address)
	}
	return address
}

func walletBinding(w payment.GatewayWithdrawal, session string) string {
	body, _ := json.Marshal([]string{w.ID.String(), w.UserID.String(), w.DomainID.String(), w.MerchantID.String(), w.Address, w.AmountRaw, w.Terms.Quote, session})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

type guardTx struct {
	db     *gorm.DB
	guard  *WalletGuard
	owner  uuid.UUID
	factor payment.WalletFactor
	now    time.Time
	step   payment.WalletStep
	count  int64
}

// The factor lock serializes challenges, OTP counters, address approvals and
// rolling limits across replicas. Refusals commit counters but no debit.
func (r *PaymentRepository) walletTx(ctx context.Context, id uuid.UUID, run func(*guardTx) error) (payment.WalletStep, error) {
	if id == uuid.Nil || r.guard == nil {
		return payment.WalletStep{}, constants.ErrBillingUnavailable
	}
	g := r.guard
	a := guardTx{guard: g, owner: id, step: payment.WalletStep{DailyLimit: g.daily, DelayHours: int(g.delay / time.Hour)}}
	err := r.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		a.db = tx
		a.factor.UserID = id
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&a.factor).Error; err != nil {
			return err
		}
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where("user_id = ?", id).Take(&a.factor).Error; err != nil {
			return err
		}
		a.now = g.now().UTC()
		if a.factor.LockedUntil != nil && a.factor.LockedUntil.After(a.now) {
			a.step.State, a.step.Until = "locked", a.factor.LockedUntil
			return nil
		}
		var total struct {
			Used  decimal.Decimal
			Count int64
		}
		if err := tx.Model(&payment.GatewayWithdrawal{}).Select("COALESCE(SUM(amount),0) AS used, COUNT(*) AS count").
			Where("user_id = ? AND created_at > ?", id, a.now.Add(-24*time.Hour)).Scan(&total).Error; err != nil {
			return err
		}
		a.count = total.Count
		a.step.Remaining = decimal.Max(decimal.Zero, g.daily.Sub(total.Used))
		if err := run(&a); err != nil {
			return err
		}
		return tx.Save(&a.factor).Error
	})
	return a.step, err
}

func (a *guardTx) refuse(kind string) error {
	a.step.State = "invalid"
	a.factor.Failures++
	if a.factor.Failures >= 5 {
		until := a.now.Add(15 * time.Minute)
		a.factor.Failures = 0
		a.factor.Challenge = ""
		a.factor.LockedUntil = &until
		a.step.State, a.step.Until = "locked", &until
		return walletAlert(a.db, a.owner, "factor_locked", kind)
	}
	return nil
}

func (a *guardTx) verify(code string) (bool, error) {
	if len(code) != 6 || len(a.factor.Secret) == 0 {
		return false, a.refuse("otp")
	}
	secret, err := a.guard.box.Open(nil, nil, a.factor.Secret, a.owner[:])
	if err != nil {
		return false, constants.ErrBillingUnavailable
	}
	defer clear(secret)
	step := a.now.Unix() / 30
	for _, counter := range []int64{step, step - 1, step + 1} {
		if counter > a.factor.LastStep && hotp.Validate(code, uint64(counter), string(secret)) {
			a.factor.LastStep = counter
			a.factor.Failures = 0
			a.factor.LockedUntil = nil
			return true, nil
		}
	}
	return false, a.refuse("otp")
}

func (a *guardTx) address(w payment.GatewayWithdrawal, register bool, code string) error {
	var addr payment.WalletAddress
	dest := normalizedDestination(w.Address)
	err := a.db.Where("user_id = ? AND chain = ? AND address = ?", a.owner, w.Terms.Chain, dest).Take(&addr).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if !register {
			a.step.State = "new_address"
			return nil
		}
		ok, err := a.verify(code)
		if err != nil || !ok {
			return err
		}
		addr = payment.WalletAddress{UserID: a.owner, Chain: w.Terms.Chain, Address: dest, ReadyAt: a.now.Add(a.guard.delay)}
		if err := a.db.Create(&addr).Error; err != nil {
			return err
		}
		if err := walletAlert(a.db, a.owner, "new_address", w.Terms.Chain); err != nil {
			return err
		}
	} else if err != nil {
		return err
	}
	if addr.ReadyAt.After(a.now) {
		a.step.State, a.step.Until = "waiting", &addr.ReadyAt
		return nil
	}
	if w.Amount.GreaterThan(a.step.Remaining) {
		a.step.State = "limit"
		return walletAlert(a.db, a.owner, "daily_limit", "")
	}
	return nil
}

func (r *PaymentRepository) WalletSecurity(ctx context.Context, owner uuid.UUID, cfg payment.WithdrawalConfig, in payment.WalletRequest) (payment.WalletStep, error) {
	return r.walletTx(ctx, owner, func(a *guardTx) error {
		f := &a.factor
		if !f.Active {
			if in.Operation != "status" && in.Proof.Session == "" {
				return constants.ErrInvalidInput
			}
			a.step.State = "setup"
			switch in.Operation {
			case "enroll":
				var u models.User
				if err := a.db.Select("password").Where("id = ?", owner).Take(&u).Error; err != nil {
					return err
				}
				if in.Password == "" || len(in.Password) > 1024 || u.Password == "" {
					return a.refuse("password")
				}
				if pass, err := helpers.ComparePasswordArgon2id(u.Password, in.Password); err != nil || !pass {
					return a.refuse("password")
				}
				key, err := totp.Generate(totp.GenerateOpts{Issuer: "Wallet", AccountName: owner.String()[:8]})
				if err != nil {
					return err
				}
				until := a.now.Add(10 * time.Minute)
				f.Secret = a.guard.box.Seal(nil, nil, []byte(key.Secret()), owner[:])
				f.PendingUntil, f.Binding = &until, in.Proof.Session
				a.step.State, a.step.URI, a.step.Until = "activate", key.URL(), &until
			case "activate":
				if f.PendingUntil == nil || f.Binding != in.Proof.Session || !a.now.Before(*f.PendingUntil) {
					return nil
				}
				ok, err := a.verify(in.Proof.Code)
				if err != nil || !ok {
					return err
				}
				f.Active, f.PendingUntil, f.Binding = true, nil, ""
				a.step.State = "ready"
				return walletAlert(a.db, owner, "factor_enabled", "")
			}
			return nil
		}
		if in.Operation == "status" {
			a.step.State = "ready"
			return nil
		}
		if (in.Operation != "prepare" && in.Operation != "register") || in.Proof.Session == "" {
			return constants.ErrInvalidInput
		}
		w, err := cfg.NewWithdrawal(owner, in.Address, in.Amount, in.Key, in.Quote)
		if err != nil {
			return err
		}
		if err := a.address(w, in.Operation == "register", in.Proof.Code); err != nil || a.step.State != "" {
			return err
		}
		if in.Operation == "register" {
			a.step.State = "ready"
			return nil
		}
		var account models.User
		if err := a.db.Select("withdrawable_balance").Where("id = ?", owner).Take(&account).Error; err != nil {
			return err
		}
		if account.WithdrawableBalance.LessThan(w.Amount) {
			a.step.State = "funds"
			return nil
		}
		until := a.now.Add(3 * time.Minute)
		f.Challenge, f.Binding, f.ValidUntil = uuid.NewString(), walletBinding(w, in.Proof.Session), &until
		a.step.State, a.step.Challenge, a.step.Until = "challenge", f.Challenge, &until
		return nil
	})
}

func (a *guardTx) authorize(w payment.GatewayWithdrawal, p payment.WalletProof) error {
	f := &a.factor
	if !f.Active || p.Session == "" || f.Challenge == "" || f.Challenge != p.Challenge || f.ValidUntil == nil ||
		!a.now.Before(*f.ValidUntil) || f.Binding != walletBinding(w, p.Session) {
		a.step.State = "expired"
		return nil
	}
	if err := a.address(w, false, ""); err != nil || a.step.State != "" {
		return err
	}
	ok, err := a.verify(p.Code)
	if err != nil || !ok {
		return err
	}
	f.Challenge, f.Binding, f.ValidUntil = "", "", nil
	if a.count >= 3 || a.step.Remaining.Sub(w.Amount).LessThanOrEqual(a.guard.daily.Div(decimal.NewFromInt(5))) {
		return walletAlert(a.db, a.owner, "unusual_volume", w.ID.String())
	}
	return nil
}
