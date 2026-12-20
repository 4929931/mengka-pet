package mokant

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Explicit opt-in; at most one own and one friend bag, with persistent receipts.
func TestCoinBagClaimLive(t *testing.T) {
	if os.Getenv("COIN_BAG_LIVE_CLAIM") != "1" {
		t.Skip("requires explicit claim opt-in")
	}
	c, db, ctx, qq, qqText, petID := capturedLiveClient(t)
	var binding int64
	if e := db.QueryRow(`SELECT id FROM qq_bindings WHERE qq_number=?`, qqText).Scan(&binding); e != nil {
		t.Fatal(e)
	}
	abs, _ := filepath.Abs(os.Getenv("CAPTURE_LIVE_DB"))
	writeDB, e := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?_pragma=busy_timeout(5000)")
	if e != nil {
		t.Fatal(e)
	}
	defer writeDB.Close()
	try := func(targetPet string) (bool, error) {
		bag, e := c.GetNativeCoinBag(ctx, qq, targetPet)
		if e != nil {
			return false, e
		}
		t.Logf("inspected bag: exists=%t status=%d opened_by_me=%t remaining=%d", bag.ID != "", bag.Status, bag.OpenedByMe, bag.LeftTimes)
		if bag.ID == "" || bag.OpenedByMe || bag.Status == 3 || bag.Status == 4 || (bag.TotalTimes > 0 && bag.LeftTimes == 0) || (bag.Expires > 0 && bag.Expires <= uint64(time.Now().Unix())) {
			return false, nil
		}
		if e = c.CheckNativeCoinBag(ctx, qq, petID, targetPet, bag.ID); e != nil {
			return false, e
		}
		r, e := writeDB.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'native_coinbag_claim',?,?) ON CONFLICT DO NOTHING`, binding, bag.ID, time.Now().Format(time.RFC3339))
		if e != nil {
			return false, e
		}
		n, _ := r.RowsAffected()
		if n == 0 {
			return false, nil
		}
		raw, e := c.SnatchCoinBag(ctx, qq, petID, bag.ID)
		status := "confirmed"
		if e != nil {
			status = "unknown"
		}
		_, persistErr := writeDB.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task='native_coinbag_claim' AND resource_id=?`, status, binding, bag.ID)
		if persistErr != nil {
			t.Error("receipt persistence failed")
		}
		if e != nil {
			return true, e
		}
		// Print only this account's confirmed reward; never credentials or card tokens.
		t.Logf("claim receipt: %s", raw)
		after, e := c.GetNativeCoinBag(ctx, qq, targetPet)
		if e != nil {
			return true, e
		}
		if after.ID == bag.ID && !after.OpenedByMe {
			return true, errWelfarePacket
		}
		t.Log("post-claim state confirmed")
		return true, nil
	}
	t.Run("own", func(t *testing.T) {
		sent, e := try(petID)
		if e != nil {
			t.Fatal(e)
		}
		if !sent {
			t.Log("no eligible unprocessed own bag; no claim sent")
		}
	})
	t.Run("friend", func(t *testing.T) {
		var whitelistText string
		if e := db.QueryRow(`SELECT auto_coin_bag_friend_whitelist FROM pet_auto_control_configs WHERE qq_binding_id=?`, binding).Scan(&whitelistText); e != nil && e != sql.ErrNoRows {
			t.Fatal(e)
		}
		var whitelist []string
		if whitelistText != "" && json.Unmarshal([]byte(whitelistText), &whitelist) != nil {
			t.Fatal("invalid whitelist")
		}
		rows, e := db.Query(`SELECT friend_qq,pet_id FROM pet_friend_library_entries WHERE qq_binding_id=? AND has_pet=1 AND pet_known=1 AND pet_id<>'' ORDER BY friend_qq LIMIT 100`, binding)
		if e != nil {
			t.Fatal(e)
		}
		type target struct{ qq, pet string }
		var targets []target
		// Optional explicit targets are restricted to other accounts already bound
		// in this database. This is a manual live test, not automatic roster import.
		for _, selected := range strings.Split(os.Getenv("COIN_BAG_LIVE_TARGET_QQS"), ",") {
			selected = strings.TrimSpace(selected)
			if selected == "" || selected == qqText {
				continue
			}
			var pet string
			if e := db.QueryRow(`SELECT p.pet_id FROM qq_bindings b JOIN pet_profiles p ON p.qq_binding_id=b.id WHERE b.qq_number=?`, selected).Scan(&pet); e != nil {
				t.Fatal("explicit target is not a configured account")
			}
			targets = append(targets, target{selected, pet})
		}
		for rows.Next() {
			var a target
			if e := rows.Scan(&a.qq, &a.pet); e != nil {
				t.Fatal(e)
			}
			targets = append(targets, a)
		}
		e = rows.Err()
		rows.Close()
		if e != nil {
			t.Fatal(e)
		}
		checked := 0
		for _, a := range targets {
			if len(whitelist) > 0 {
				allowed := false
				for _, v := range whitelist {
					if v == a.qq {
						allowed = true
					}
				}
				if !allowed {
					continue
				}
			}
			checked++
			sent, e := try(a.pet)
			if e != nil {
				t.Fatal(e)
			}
			if sent {
				return
			}
		}
		t.Logf("checked %d allowed friends; no eligible unprocessed bag; no claim sent", checked)
	})
}
