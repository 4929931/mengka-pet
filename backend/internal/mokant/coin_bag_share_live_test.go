package mokant

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Explicit manual test: one friend's current bag, sent only to the testing account.
func TestCoinBagFriendShareLive(t *testing.T) {
	if os.Getenv("COIN_BAG_LIVE_SHARE") != "1" {
		t.Skip("requires share opt-in")
	}
	friend := os.Getenv("COIN_BAG_LIVE_SHARE_FRIEND")
	if friend == "" {
		t.Fatal("requires explicit friend")
	}
	c, db, ctx, qq, qqText, petID := capturedLiveClient(t)
	if friend == qqText {
		t.Fatal("requires another owner")
	}
	targetPet, has, known, _, e := c.InspectFriendPet(ctx, qq, friend)
	if e != nil || !has || !known || targetPet == "" {
		t.Fatalf("friend pet unresolved: %v", e)
	}
	bag, e := c.GetNativeCoinBag(ctx, qq, targetPet)
	if e != nil {
		t.Fatal(e)
	}
	if bag.ID == "" || bag.Status == 4 || (bag.Expires > 0 && bag.Expires <= uint64(time.Now().Unix())) {
		t.Fatal("no current shareable bag")
	}
	if e = c.CheckNativeCoinBag(ctx, qq, petID, targetPet, bag.ID); e != nil {
		t.Fatal(e)
	}
	card, e := c.GetCoinBagArk(ctx, qq, targetPet, friend, bag.ID)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("current friend bag validated: friend=%s status=%d", friend, bag.Status)
	var binding, protocol int64
	if e = db.QueryRow(`SELECT id,protocol_id FROM qq_bindings WHERE qq_number=?`, qqText).Scan(&binding, &protocol); e != nil {
		t.Fatal(e)
	}
	// Match the panel: stored login preferences can differ from the online instance.
	if current, _, ok := c.CachedProtocolID(qq); ok {
		protocol = current
	} else {
		t.Fatal("online protocol unavailable")
	}
	abs, _ := filepath.Abs(os.Getenv("CAPTURE_LIVE_DB"))
	w, e := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?_pragma=busy_timeout(5000)")
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	resource := targetPet + ":" + bag.ID
	r, e := w.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'coin_bag_friend_share',?,?) ON CONFLICT DO NOTHING`, binding, resource, time.Now().Format(time.RFC3339))
	if e != nil {
		t.Fatal(e)
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		t.Fatal("bag already shared or pending verification; no duplicate send")
	}
	_, sendErr := c.SendFriendArk(ctx, qq, protocol, qq, card)
	coins := uint64(0)
	if sendErr == nil {
		t.Log("card send to own QQ acknowledged")
		coins, e = c.ReportCoinBagShare(ctx, qq, targetPet, bag.ID)
	} else {
		e = sendErr
	}
	status := "confirmed"
	if e != nil {
		status = "unknown"
	}
	_, persistErr := w.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task='coin_bag_friend_share' AND resource_id=?`, status, binding, resource)
	if persistErr != nil {
		t.Fatal(persistErr)
	}
	report := map[string]any{"account": qqText, "friend": friend, "recipient": qqText, "at": time.Now().Format(time.RFC3339), "send_acknowledged": sendErr == nil, "reward_confirmed": e == nil, "coins": coins, "status": status}
	if path := os.Getenv("COIN_BAG_LIVE_SHARE_REPORT"); path != "" {
		b, _ := json.MarshalIndent(report, "", "  ")
		if err := os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("friend bag sharing confirmed: recipient=%s reward=%d coins", qqText, coins)
}
