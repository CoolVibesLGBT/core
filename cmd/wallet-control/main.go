package main

import (
	"context"
	"core/models/payment"
	"fmt"
	"log"
	"os"
	"time"

	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func main() {
	const usage = "usage: wallet-control status | alerts"
	if len(os.Args) != 2 || (os.Args[1] != "status" && os.Args[1] != "alerts") {
		log.Fatal(usage)
	}
	dsn := os.Getenv("DATABASE_URL")
	if dsn == "" {
		log.Fatal("DATABASE_URL required")
	}
	db, err := gorm.Open(postgres.Open(dsn), &gorm.Config{Logger: logger.Discard})
	if err != nil {
		log.Fatal("wallet database unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db = db.WithContext(ctx)
	if os.Args[1] == "alerts" {
		var alerts []payment.WalletAlert
		if err := db.Order("created_at DESC").Limit(50).Find(&alerts).Error; err != nil {
			log.Fatal(err)
		}
		for _, a := range alerts {
			owner := "-"
			if a.UserID != nil {
				owner = a.UserID.String()
			}
			fmt.Printf("%s %s %s owner=%s ref=%q\n", a.CreatedAt.UTC().Format(time.RFC3339), a.ID, a.Kind, owner, a.Reference)
		}
		return
	}
	var runs []payment.WalletReconciliation
	if err := db.Find(&runs).Error; err != nil {
		log.Fatal(err)
	}
	if len(runs) == 0 {
		fmt.Println("No reconciliation recorded yet.")
	}
	for _, r := range runs {
		fmt.Printf("domain=%s checked=%v complete=%t findings=%d next=%v\n", r.DomainID, r.CheckedAt, r.Complete, r.Findings, r.NextRun)
	}
}
