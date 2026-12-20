package mokant

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTouchCoinsLive(t *testing.T) {
	if os.Getenv("TOUCH_COINS_LIVE") != "1" {
		t.Skip("explicit live opt in required")
	}
	c, db, ctx, qq, qqText, ownPet := capturedLiveClient(t)
	coins, err := c.GetNativePetCoins(ctx, qq, ownPet)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("account=%s native balance=%d", qqText, coins)
	raw, err := c.GetPetVitals(ctx, qq, ownPet)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("independent balance read: %s", PetOperationResponse(raw, "vitals"))
	p, err := c.welfarePacket(ctx, qq, 0x985d, 0, packetNumber(packetNumber(nil, 2, 2), 6, 0))
	body, err := packetBody(p, err)
	if err != nil {
		t.Fatal(err)
	}
	items, _, _, err := decodePetFriendRank(body)
	if err != nil {
		t.Fatal(err)
	}
	sparks := map[string]bool{}
	for _, row := range body[1] {
		entry, _ := readWireMessage(row.bytes)
		pet, _ := dailyShareMessage(entry, 1)
		spark, _ := dailyShareMessage(entry, 10)
		sparks[wireText(pet, 5)] = wireText(spark, 4) != ""
		t.Logf("pet friend=%s spark=%t", wireText(pet, 5), wireText(spark, 4) != "")
	}
	if os.Getenv("TOUCH_COINS_SEND") != "1" {
		return
	}
	friend := os.Getenv("TOUCH_COINS_FRIEND")
	var petID string
	for _, item := range items {
		if item.QQ == friend && friend != qqText {
			petID = item.PetID
		}
	}
	if petID == "" || !sparks[friend] {
		t.Fatal("selected friend absent from pet level list")
	}
	var binding int64
	if err = db.QueryRow(`SELECT id FROM qq_bindings WHERE qq_number=?`, qqText).Scan(&binding); err != nil {
		t.Fatal(err)
	}
	abs, _ := filepath.Abs(os.Getenv("CAPTURE_LIVE_DB"))
	w, err := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?_pragma=busy_timeout(5000)")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	resource := time.Now().In(time.FixedZone("CST", 8*3600)).Format("2006-01-02") + ":" + friend
	// Explicitly requested repeat probes retain the original daily receipt.
	// Reusing the same repeat ID still cannot submit a second time.
	if repeat := os.Getenv("TOUCH_COINS_REPEAT_ID"); repeat != "" {
		resource += ":requested-repeat:" + repeat
	}
	r, err := w.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'native_touch_coins_live',?,?) ON CONFLICT DO NOTHING`, binding, resource, time.Now().Format(time.RFC3339))
	if err != nil {
		t.Fatal(err)
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		t.Fatal("already submitted today; no replay")
	}
	result, err := c.TouchFriendPetCoins(ctx, qq, friend, petID, ownPet)
	status := "confirmed"
	if err != nil {
		status = "unknown"
	}
	if _, e := w.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task='native_touch_coins_live' AND resource_id=?`, status, binding, resource); e != nil {
		t.Fatal(e)
	}
	report := map[string]any{"account": qqText, "friend": friend, "resource": resource, "result": result}
	if err != nil {
		report["error"] = err.Error()
	}
	if path := os.Getenv("TOUCH_COINS_REPORT"); path != "" {
		data, _ := json.MarshalIndent(report, "", "  ")
		if e := os.WriteFile(path, data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	t.Log(result.BalanceMessage())
	if !result.BalanceChecked {
		t.Fatal("balance not checked")
	}
}
