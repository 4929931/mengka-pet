package mokant

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"qq-pet/backend/internal/config"
)

// Explicit opt-in only. Uses this project's implementation against the selected node.
func TestAdMilkLive(t *testing.T) {
	path, qqText := os.Getenv("AD_MILK_LIVE_DB"), os.Getenv("AD_MILK_LIVE_QQ")
	if path == "" || qqText == "" {
		t.Skip("live test requires database and selected QQ")
	}
	qq, err := strconv.ParseInt(qqText, 10, 64)
	if err != nil {
		t.Fatal("invalid QQ")
	}
	absolute, err := filepath.Abs(path)
	if err != nil {
		t.Fatal("invalid database path")
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(absolute)+"?mode=ro")
	if err != nil {
		t.Fatal("database unavailable")
	}
	defer db.Close()
	var host, token, petID string
	var port int
	err = db.QueryRow(`SELECT n.host,n.port,n.token,p.pet_id FROM qq_bindings b JOIN mokant_nodes n ON n.id=b.node_id JOIN pet_profiles p ON p.qq_binding_id=b.id WHERE b.qq_number=?`, qqText).Scan(&host, &port, &token, &petID)
	if err != nil {
		t.Fatalf("selected account configuration unavailable: %v", err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	client := NewClient(config.Config{Version: "ad-milk-live-test"}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	client.Configure(host, port, token)
	client.Start(ctx)
	defer client.Stop()
	deadline := time.Now().Add(15 * time.Second)
	for !client.Status().Connected && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !client.Status().Connected {
		t.Fatal("node connection/authentication failed")
	}
	status, protocol, err := client.BotStatusForQQ(ctx, qq)
	if err != nil || status != 1 {
		t.Fatalf("selected account is not confirmed online (status=%d)", status)
	}
	t.Logf("node authenticated; selected account online; protocol=%d", protocol)
	client.StartBotCache(ctx)
	deadline = time.Now().Add(10 * time.Second)
	for !client.BotCacheReady() && time.Now().Before(deadline) {
		time.Sleep(100 * time.Millisecond)
	}
	if !client.BotCacheReady() {
		t.Fatal("online protocol cache unavailable")
	}
	state, err := client.GetAdMilkState(ctx, qq, petID)
	if err != nil {
		t.Fatalf("panel query failed: %v", err)
	}
	stock, err := client.adMilkStock(ctx, qq, petID)
	if err != nil {
		t.Fatalf("stock query failed: %v", err)
	}
	t.Logf("before: claimed=%t eligible=%t stock=%d", state.Claimed, state.Eligible, stock)
	if state.Claimed {
		t.Log("already claimed today; no report submitted")
		return
	}
	if !state.Eligible {
		t.Log("not eligible; no report submitted")
		return
	}
	if os.Getenv("AD_MILK_LIVE_CLAIM") != "1" {
		t.Log("read-only check complete")
		return
	}
	receipt, err := client.ClaimAdMilk(ctx, qq, petID)
	if err != nil {
		t.Fatalf("single claim failed; no automatic retry: %v", err)
	}
	t.Logf("confirmed receipt: already=%t stock_before=%d stock_after=%d delta=%d", receipt.Already, receipt.StockBefore, receipt.StockAfter, receipt.StockAfter-receipt.StockBefore)
}
