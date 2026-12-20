package auth

import (
	"path/filepath"
	"testing"

	"qq-pet/backend/internal/database"
	"qq-pet/backend/internal/wallet"
)

func TestAdminWalletInitialization(t *testing.T) {
	db, err := database.Open(filepath.Join(t.TempDir(), "admin.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	wallets := wallet.NewService(db)
	check := func(id, balance int64) {
		t.Helper()
		got, err := wallets.Get(id)
		if err != nil || got.Coins != balance || got.UpdatedAt == "" {
			t.Fatalf("wallet for %d: got %+v, err=%v, want balance %d", id, got, err, balance)
		}
	}
	if err := EnsureAdmin(db, "first_admin", "test-password"); err != nil {
		t.Fatal(err)
	}
	var id int64
	if err := db.QueryRow("SELECT id FROM users WHERE username='first_admin'").Scan(&id); err != nil {
		t.Fatal(err)
	}
	check(id, 0)
	if _, err := wallets.Adjust(id, id, 130, "test"); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAdmin(db, "first_admin", "test-password"); err != nil {
		t.Fatal(err)
	}
	check(id, 130)
	// 旧数据库启动时只走迁移，已有管理员不会再次触发首次初始化。
	if _, err := db.Exec(`INSERT INTO users (id, username, password_hash, role) VALUES
		(21, 'legacy_admin', 'unused', 'admin'), (22, 'restart_admin', 'unused', 'admin'),
		(23, 'normal_user', 'unused', 'user')`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAdmin(db, "normal_user", "test-password"); err == nil {
		t.Fatal("non-admin username accepted")
	}
	if err := EnsureAdmin(db, "legacy_admin", "test-password"); err != nil {
		t.Fatal(err)
	}
	check(21, 0)
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	check(22, 0)
	check(id, 130)
	if _, total, err := wallets.Transactions(id, 1, 20); err != nil || total != 1 {
		t.Fatalf("unexpected transactions after reinitialization: total=%d err=%v", total, err)
	}
}

func TestAdminCreationRollsBackOnWalletError(t *testing.T) {
	db, err := database.Open(":memory:")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TRIGGER fail_wallet BEFORE INSERT ON wallets
		BEGIN SELECT RAISE(ABORT, 'wallet failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := EnsureAdmin(db, "test_admin", "test-password"); err == nil {
		t.Fatal("expected wallet initialization failure")
	}
	var count int
	if err := db.QueryRow("SELECT COUNT(*) FROM users").Scan(&count); err != nil || count != 0 {
		t.Fatalf("admin did not roll back: count=%d err=%v", count, err)
	}
}
