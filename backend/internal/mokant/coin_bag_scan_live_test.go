package mokant

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

// Manual opt-in: scan the live roster, then claim at most one eligible friend bag.
func TestCoinBagScanAllLive(t *testing.T) {
	if os.Getenv("COIN_BAG_LIVE_SCAN_ALL") != "1" {
		t.Skip("requires full roster scan opt-in")
	}
	c, db, ctx, qq, qqText, petID := capturedLiveClient(t)
	raw, err := c.GetFriendList(ctx, qq)
	if err != nil {
		t.Fatal(err)
	}
	var value any
	if err = json.Unmarshal(raw, &value); err != nil {
		t.Fatal(err)
	}
	total := 0
	var items func(any) []any
	items = func(v any) []any {
		if a, ok := v.([]any); ok {
			return a
		}
		if m, ok := v.(map[string]any); ok {
			if n, ok := m["total_count"].(float64); ok {
				total = int(n)
			}
			for _, k := range []string{"data", "friends", "friend_list", "items"} {
				if a := items(m[k]); a != nil {
					return a
				}
			}
		}
		return nil
	}
	list := items(value)
	if list == nil {
		t.Fatal("friend list format unrecognized")
	}
	if total > len(list) {
		t.Fatalf("incomplete roster: returned=%d reported=%d", len(list), total)
	}
	type candidate struct {
		QQ  string
		Pet string
		Bag NativeCoinBag
	}
	var eligible []candidate
	stats := map[string]int{"returned": len(list), "reported_total": total}
	seen := map[string]bool{}
	t.Logf("live roster returned=%d reported_total=%d", len(list), total)
	for _, entry := range list {
		m, ok := entry.(map[string]any)
		if !ok {
			stats["invalid_entry"]++
			continue
		}
		friend := ""
		for _, key := range []string{"user_id", "friend_id", "qq", "uin"} {
			switch v := m[key].(type) {
			case string:
				if n, e := strconv.ParseInt(v, 10, 64); e == nil && n > 0 {
					friend = v
				}
			case float64:
				if v > 0 && v == float64(int64(v)) {
					friend = strconv.FormatInt(int64(v), 10)
				}
			}
			if friend != "" {
				break
			}
		}
		if friend == "" {
			stats["invalid_entry"]++
			continue
		}
		if seen[friend] {
			stats["duplicate"]++
			continue
		}
		seen[friend] = true
		if friend == qqText {
			stats["self"]++
			continue
		}
		stats["checked"]++
		probeCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		targetPet, hasPet, known, _, e := c.InspectFriendPet(probeCtx, qq, friend)
		cancel()
		if e != nil || !known || (hasPet && targetPet == "") {
			stats["probe_failed"]++
			t.Logf("friend=%s pet probe unresolved error=%v", friend, e)
		} else if !hasPet {
			stats["no_pet"]++
		} else {
			stats["has_pet"]++
			bag, e := c.GetNativeCoinBag(ctx, qq, targetPet)
			if e != nil {
				stats["bag_failed"]++
				t.Logf("friend=%s bag query failed: %v", friend, e)
			} else if bag.ID == "" {
				stats["no_bag"]++
			} else {
				stats["has_bag"]++
				ready := !bag.OpenedByMe && bag.Status != 3 && bag.Status != 4 && !(bag.TotalTimes > 0 && bag.LeftTimes == 0) && !(bag.Expires > 0 && bag.Expires <= uint64(time.Now().Unix()))
				t.Logf("friend=%s bag status=%d opened=%t remaining=%d eligible=%t", friend, bag.Status, bag.OpenedByMe, bag.LeftTimes, ready)
				if ready {
					eligible = append(eligible, candidate{friend, targetPet, bag})
				}
			}
		}
		if stats["checked"]%10 == 0 {
			b, _ := json.Marshal(stats)
			t.Logf("progress %s", b)
		}
		if ctx.Err() != nil {
			t.Fatal(ctx.Err())
		}
		time.Sleep(150 * time.Millisecond)
	}
	stats["eligible"] = len(eligible)
	b, _ := json.Marshal(stats)
	t.Logf("scan complete %s", b)
	if path := os.Getenv("COIN_BAG_LIVE_SCAN_REPORT"); path != "" {
		report, _ := json.MarshalIndent(map[string]any{"account": qqText, "at": time.Now().Format(time.RFC3339), "stats": stats}, "", "  ")
		if e := os.WriteFile(path, report, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if len(eligible) == 0 {
		t.Log("no eligible friend bag; no claim sent")
		return
	}
	if os.Getenv("COIN_BAG_LIVE_CLAIM") != "1" {
		t.Log("claim not enabled")
		return
	}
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
	for _, target := range eligible {
		if e = c.CheckNativeCoinBag(ctx, qq, petID, target.Pet, target.Bag.ID); e != nil {
			t.Logf("friend=%s preflight failed: %v", target.QQ, e)
			continue
		}
		r, e := writeDB.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'native_coinbag_claim',?,?) ON CONFLICT DO NOTHING`, binding, target.Bag.ID, time.Now().Format(time.RFC3339))
		if e != nil {
			t.Fatal(e)
		}
		n, _ := r.RowsAffected()
		if n == 0 {
			continue
		}
		receipt, claimErr := c.SnatchCoinBag(ctx, qq, petID, target.Bag.ID)
		status := "confirmed"
		if claimErr != nil {
			status = "unknown"
		}
		if _, e = writeDB.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task='native_coinbag_claim' AND resource_id=?`, status, binding, target.Bag.ID); e != nil {
			t.Fatal(e)
		}
		if claimErr != nil {
			t.Fatal(claimErr)
		}
		t.Logf("friend=%s confirmed claim receipt=%s", target.QQ, receipt)
		after, e := c.GetNativeCoinBag(ctx, qq, target.Pet)
		if e != nil {
			t.Fatal(e)
		}
		if after.ID == target.Bag.ID && !after.OpenedByMe {
			t.Fatal(fmt.Errorf("claim receipt received but post-claim flag not confirmed"))
		}
		t.Log("post-claim state confirmed")
		return
	}
	t.Log("eligible bags already reserved or preflight failed; no claim sent")
}
