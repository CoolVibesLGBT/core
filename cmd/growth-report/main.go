// Command growth-report prints internal aggregate counts. It exposes no HTTP route.
package main

import (
	"context"
	"core/constants"
	_ "embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/jackc/pgx/v5"
)

//go:embed community.sql
var communitySQL string

func community(ctx context.Context, url string, end time.Time) (json.RawMessage, error) {
	if url == "" {
		return nil, errors.New("missing GROWTH_DATABASE_URL")
	}
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		return nil, errors.New("cannot connect to reporting database")
	}
	defer func() { _ = db.Close(ctx) }()
	tx, err := db.BeginTx(ctx, pgx.TxOptions{AccessMode: pgx.ReadOnly})
	if err != nil {
		return nil, errors.New("cannot start read-only transaction")
	}
	defer func() { _ = tx.Rollback(ctx) }()
	data, err := measure(ctx, tx, end)
	if err != nil {
		return nil, errors.New("community query failed, check schema and read permissions")
	}
	return data, nil
}

func measure(ctx context.Context, tx pgx.Tx, end time.Time) (json.RawMessage, error) {
	if _, err := tx.Exec(ctx, "SET LOCAL TIME ZONE 'UTC'"); err != nil {
		return nil, err
	}
	var data json.RawMessage
	err := tx.QueryRow(ctx, communitySQL, end, constants.DefaultSystemUsers).Scan(&data)
	return data, err
}

func run(ctx context.Context) error {
	payments := flag.Bool("stripe", false, "Report paid Premium invoices instead of community activity")
	flag.Parse()
	end := time.Now().UTC().Truncate(24 * time.Hour)
	report := map[string]any{"end_exclusive_utc": end}
	if *payments {
		start := end.AddDate(0, 0, -30)
		result, err := invoices(ctx, start, end)
		if err != nil {
			return err
		}
		report["invoice_created_from_utc"] = start
		report["premium"] = result
	} else {
		result, err := community(ctx, os.Getenv("GROWTH_DATABASE_URL"), end)
		if err != nil {
			return err
		}
		report["community"] = result
	}
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(report)
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	err := run(ctx)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
