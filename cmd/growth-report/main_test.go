package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stripe/stripe-go/v87"
)

func TestCommunity(t *testing.T) {
	url := os.Getenv("TEST_DATABASE_URL")
	if url == "" {
		t.Skip("requires TEST_DATABASE_URL")
	}
	ctx := context.Background()
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal("test database unavailable")
	}
	defer func() { _ = db.Close(ctx) }()
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	exec := func(sql string) {
		t.Helper()
		if _, err := tx.Exec(ctx, sql); err != nil {
			t.Fatal(err)
		}
	}
	exec(`
 SET LOCAL TIME ZONE 'UTC';
 CREATE TEMP TABLE users(
  id int PRIMARY KEY, user_name text, created_at timestamptz, domain text DEFAULT 'coolvibes',
  is_bot bool DEFAULT false, user_role text DEFAULT 'user', deleted_at timestamptz, privacy_level text DEFAULT 'public'
 ) ON COMMIT DROP;
 CREATE TEMP TABLE posts(
  id int PRIMARY KEY, author_id int, parent_id int, created_at timestamptz, audience text DEFAULT 'public',
  post_kind text DEFAULT 'post', domain text DEFAULT 'coolvibes', published bool DEFAULT true, deleted_at timestamptz
 ) ON COMMIT DROP;`)
	end := time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)
	check := func(expected string) {
		t.Helper()
		data, err := measure(ctx, tx, end)
		if err != nil {
			t.Fatal(err)
		}
		var equal bool
		if err := tx.QueryRow(ctx, "SELECT $1::jsonb = $2::jsonb", data, expected).Scan(&equal); err != nil {
			t.Fatal(err)
		}
		if !equal {
			t.Fatalf("unexpected aggregate %s", data)
		}
	}
	check(`{"registrations_30d":0,"first_24h":{"eligible":0,"contributors":0},
 "public_contributors_7d":0,"replies_to_others_7d":0,"public_contribution_by_signup_day":{
 "d1":{"eligible":0,"contributors":0,"percent":null},"d7":{"eligible":0,"contributors":0,"percent":null},
 "d30":{"eligible":0,"contributors":0,"percent":null}}}`)
	exec(`
 INSERT INTO users(id,user_name,created_at) VALUES
 (1,'alice','2026-12-23 12:00'),(2,'bob','2026-12-23'),(3,'new','2026-12-30'),
 (4,'SUPPORT','2026-12-23'),(5,'robot','2026-12-23'),(6,'other','2026-12-23'),
 (7,'restricted','2026-12-23'),(8,'staff','2026-12-23'),(9,'removed','2026-12-23'),
 (10,'older','2026-11-30');
 UPDATE users SET is_bot=true WHERE id=5;
 UPDATE users SET domain='other' WHERE id=6;
 UPDATE users SET privacy_level='private' WHERE id=7;
 UPDATE users SET user_role='admin' WHERE id=8;
 UPDATE users SET deleted_at=now() WHERE id=9;
 INSERT INTO posts(id,author_id,parent_id,created_at,audience,post_kind) VALUES
 (1,1,NULL,'2026-12-24 11:59','public','status'),
 (2,1,1,'2026-12-30','public','post'),
 (3,1,1,'2026-12-30 22:00','public','post'),
 (4,2,NULL,'2026-12-30','private','post'),
 (5,2,NULL,'2026-12-30','public','message'),
 (6,2,NULL,'2026-12-30','public','checkin'),
 (7,3,1,'2026-12-30','public','post'),
 (8,4,1,'2026-12-30','public','post'),
 (9,7,1,'2026-12-30','public','post'),
 (10,2,NULL,'2026-12-31','public','post'),
 (11,10,NULL,'2026-12-30','public','post');`)
	check(`{"registrations_30d":4,"first_24h":{"eligible":4,"contributors":1},
 "public_contributors_7d":3,"replies_to_others_7d":1,"public_contribution_by_signup_day":{
 "d1":{"eligible":4,"contributors":1,"percent":25},"d7":{"eligible":4,"contributors":1,"percent":25},
 "d30":{"eligible":1,"contributors":1,"percent":100}}}`)
}

func TestPremiumPayment(t *testing.T) {
	valid := func() *stripe.Invoice {
		var inv stripe.Invoice
		if err := json.Unmarshal([]byte(`{"livemode":true,"currency":"eur","status":"paid","amount_paid":900,
 "lines":{"data":[{"pricing":{"price_details":{"price":"price_month"}}}]},
 "payments":{"data":[{"livemode":true,"currency":"eur","status":"paid","amount_paid":900,
 "payment":{"type":"payment_intent","payment_intent":"pi_fixture"}}]}}`), &inv); err != nil {
			t.Fatal(err)
		}
		return &inv
	}
	if !premiumPayment(valid(), "price_month", "price_year") {
		t.Fatal("expected reconciled Premium payment")
	}
	for name, edit := range map[string]func(*stripe.Invoice){
		"test":       func(i *stripe.Invoice) { i.Livemode = false },
		"trial":      func(i *stripe.Invoice) { i.AmountPaid = 0 },
		"unpaid":     func(i *stripe.Invoice) { i.Status = "open" },
		"manual":     func(i *stripe.Invoice) { i.Payments.Data[0].Payment.Type = "payment_record" },
		"unexpanded": func(i *stripe.Invoice) { i.Payments = nil },
		"partial":    func(i *stripe.Invoice) { i.Payments.Data[0].AmountPaid-- },
		"currency":   func(i *stripe.Invoice) { i.Payments.Data[0].Currency = "usd" },
		"truncated":  func(i *stripe.Invoice) { i.Lines.HasMore = true },
		"mixed": func(i *stripe.Invoice) {
			line := valid().Lines.Data[0]
			line.Pricing.PriceDetails.Price.ID = "price_other"
			i.Lines.Data = append(i.Lines.Data, line)
		},
	} {
		inv := valid()
		edit(inv)
		if premiumPayment(inv, "price_month", "price_year") {
			t.Errorf("counted %s invoice", name)
		}
	}
}
