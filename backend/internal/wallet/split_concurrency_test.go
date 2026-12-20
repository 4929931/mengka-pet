package wallet

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"

	"qq-pet/backend/internal/database"
)

func splitWalletFixture(t *testing.T) (*database.DB, *Service) {
	t.Helper()
	db, err := database.Open(filepath.Join(t.TempDir(), "wallet.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	tx, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for id := int64(1); id <= 2; id++ {
		if _, err := tx.Exec("INSERT INTO users (id, username, password_hash) VALUES (?, ?, 'test')", id, fmt.Sprintf("user%d", id)); err != nil {
			t.Fatal(err)
		}
		if err := CreateForUserTx(tx, id, 10000); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	return db, NewService(db)
}

func TestSplitPoolsConcurrentTransfersConserveBalance(t *testing.T) {
	db, service := splitWalletFixture(t)
	const clients = 100
	start := make(chan struct{})
	results := make(chan error, clients)
	var workers sync.WaitGroup
	for i := 0; i < clients; i++ {
		workers.Go(func() {
			<-start
			if _, err := service.Transfer(1, 2, 1, "user2"); err != nil {
				results <- err
				return
			}
			_, err := service.Get(1)
			results <- err
		})
	}
	close(start)
	workers.Wait()
	close(results)
	for err := range results {
		if err != nil {
			t.Error(err)
		}
	}
	first, err := service.Get(1)
	if err != nil {
		t.Fatal(err)
	}
	second, err := service.Get(2)
	if err != nil {
		t.Fatal(err)
	}
	if first.Coins != 10000-clients || second.Coins != 10000+clients {
		t.Fatalf("balance not conserved: first=%d second=%d", first.Coins, second.Coins)
	}
	var count int
	var total int64
	if err := db.QueryRow("SELECT COUNT(*), SUM(amount) FROM wallet_transactions WHERE transaction_type IN ('transfer_in','transfer_out')").Scan(&count, &total); err != nil {
		t.Fatal(err)
	}
	if count != 2*clients || total != 0 {
		t.Fatalf("transfer ledger count=%d total=%d", count, total)
	}
}

func TestSplitPoolsConcurrentRedeemIsExactlyOnce(t *testing.T) {
	db, service := splitWalletFixture(t)
	codes, err := service.GenerateCodes(1, 123, 1)
	if err != nil {
		t.Fatal(err)
	}
	const clients = 64
	start := make(chan struct{})
	failures := make(chan error, clients)
	var successful atomic.Int64
	var workers sync.WaitGroup
	for i := 0; i < clients; i++ {
		workers.Go(func() {
			<-start
			_, amount, err := service.Redeem(2, codes[0])
			switch {
			case err == nil:
				successful.Add(1)
				if amount != 123 {
					failures <- fmt.Errorf("redeemed amount %d", amount)
				}
			case !errors.Is(err, ErrRedeemCode):
				failures <- err
			}
		})
	}
	close(start)
	workers.Wait()
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	value, err := service.Get(2)
	if err != nil {
		t.Fatal(err)
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM wallet_transactions WHERE transaction_type = 'redeem_code'").Scan(&count); err != nil {
		t.Fatal(err)
	}
	if successful.Load() != 1 || count != 1 || value.Coins != 10123 {
		t.Fatalf("success=%d ledger=%d coins=%d", successful.Load(), count, value.Coins)
	}
}
