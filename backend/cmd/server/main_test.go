package main

import (
	"bufio"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/crypto/bcrypt"

	"qq-pet/backend/internal/config"
	"qq-pet/backend/internal/database"
)

func startupDB(t *testing.T) database.Store {
	t.Helper()
	for _, key := range []string{"BACKEND_HOST", "BACKEND_PORT", "ADMIN_USERNAME", "ADMIN_PASSWORD", "DATABASE_PATH"} {
		t.Setenv(key, "")
	}
	db, err := database.Open(filepath.Join(t.TempDir(), "startup.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := database.Migrate(db); err != nil {
		t.Fatal(err)
	}
	return db
}

func TestInteractiveSetupAndAddressOverride(t *testing.T) {
	db := startupDB(t)
	reader := bufio.NewReader(strings.NewReader("2345\nold_admin\nlocal-test-only\n"))
	cfg := config.Load()
	if err := loadOrInitializeAddress(db, &cfg, reader); err != nil || cfg.Addr != ":2345" {
		t.Fatalf("interactive address %q, err=%v", cfg.Addr, err)
	}
	if err := loadOrInitializeAdmin(db, reader); err != nil {
		t.Fatal(err)
	}
	t.Setenv("BACKEND_HOST", "::1")
	t.Setenv("BACKEND_PORT", "2346")
	cfg = config.Load()
	if err := loadOrInitializeAddress(db, &cfg, reader); err != nil || cfg.Addr != "[::1]:2346" {
		t.Fatalf("override %q, err=%v", cfg.Addr, err)
	}
	t.Setenv("BACKEND_HOST", "")
	t.Setenv("BACKEND_PORT", "")
	cfg = config.Load()
	if err := loadOrInitializeAddress(db, &cfg, reader); err != nil || cfg.Addr != ":2345" {
		t.Fatalf("saved setting changed to %q, err=%v", cfg.Addr, err)
	}
}

func TestEnvironmentSetupDoesNotReplaceAdmin(t *testing.T) {
	db := startupDB(t)
	reader := bufio.NewReader(strings.NewReader(""))
	t.Setenv("BACKEND_HOST", "0.0.0.0")
	t.Setenv("BACKEND_PORT", "2345")
	t.Setenv("DATABASE_PATH", "custom.db")
	t.Setenv("ADMIN_USERNAME", "portal_admin")
	t.Setenv("ADMIN_PASSWORD", "test-only-$pass")
	t.Setenv("COOKIE_SECURE", "true")
	cfg := config.Load()
	if !cfg.CookieSecure || cfg.DatabasePath != "custom.db" {
		t.Fatal("ignored deployment settings")
	}
	if err := loadOrInitializeAddress(db, &cfg, reader); err != nil || cfg.Addr != "0.0.0.0:2345" {
		t.Fatalf("env address %q, err=%v", cfg.Addr, err)
	}
	if err := loadOrInitializeAdmin(db, reader); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ADMIN_USERNAME", "different")
	t.Setenv("ADMIN_PASSWORD", "")
	if err := loadOrInitializeAdmin(db, reader); err != nil {
		t.Fatal(err)
	}
	var username, hash string
	if err := db.QueryRow("SELECT username, password_hash FROM users WHERE role='admin'").Scan(&username, &hash); err != nil {
		t.Fatal(err)
	}
	if username != "portal_admin" || bcrypt.CompareHashAndPassword([]byte(hash), []byte("test-only-$pass")) != nil {
		t.Fatal("admin not initialized correctly")
	}
}

func TestInvalidStartupSettings(t *testing.T) {
	db := startupDB(t)
	reader := bufio.NewReader(strings.NewReader(""))
	t.Setenv("BACKEND_PORT", "70000")
	cfg := config.Load()
	if err := loadOrInitializeAddress(db, &cfg, reader); err == nil {
		t.Fatal("accepted invalid port")
	}
	t.Setenv("ADMIN_USERNAME", "portal_admin")
	if err := loadOrInitializeAdmin(db, reader); err == nil {
		t.Fatal("accepted missing password on first start")
	}
}
