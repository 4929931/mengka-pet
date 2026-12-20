package mokant

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWorkAdLive(t *testing.T) {
	if os.Getenv("WORK_AD_LIVE_READ") != "1" {
		t.Skip("requires work ad live opt-in")
	}
	c, db, ctx, qq, qqText, petID := capturedLiveClient(t)
	story := os.Getenv("WORK_AD_LIVE_STORY")
	var e error
	if story == "" {
		e = db.QueryRow(`SELECT r.resource_id FROM pet_protocol_receipts r JOIN qq_bindings b ON b.id=r.qq_binding_id WHERE b.qq_number=? AND r.task='work_coffee' AND r.status='confirmed' ORDER BY r.created_at DESC LIMIT 1`, qqText).Scan(&story)
		if e != nil {
			t.Fatal(e)
		}
	}
	state, e := c.GetWorkAd(ctx, qq, petID, story, 0)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("settled work: story=%s total=%d bonus=%d claimed=%t available=%t", story, state.TotalCoins, state.Bonus, state.Claimed, state.Available)
	if os.Getenv("WORK_AD_LIVE_CLAIM") != "1" || !state.Available {
		return
	}
	var binding int64
	if e = db.QueryRow(`SELECT id FROM qq_bindings WHERE qq_number=?`, qqText).Scan(&binding); e != nil {
		t.Fatal(e)
	}
	abs, _ := filepath.Abs(os.Getenv("CAPTURE_LIVE_DB"))
	w, e := sql.Open("sqlite", "file:"+filepath.ToSlash(abs)+"?_pragma=busy_timeout(5000)")
	if e != nil {
		t.Fatal(e)
	}
	defer w.Close()
	// A separate task identifies the advertisement report; the earlier 975b probe is retained.
	r, e := w.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'work_ad_reward_report',?,?) ON CONFLICT DO NOTHING`, binding, story, time.Now().Format(time.RFC3339))
	if e != nil {
		t.Fatal(e)
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		t.Fatal("advertisement already submitted or pending; refusing duplicate report")
	}
	after, claimErr := c.ClaimWorkAd(ctx, qq, petID, state)
	status := "confirmed"
	if claimErr != nil {
		status = "unknown"
	}
	if _, e = w.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task='work_ad_reward_report' AND resource_id=?`, status, binding, story); e != nil {
		t.Fatal(e)
	}
	if path := os.Getenv("WORK_AD_LIVE_REPORT"); path != "" {
		b, _ := json.MarshalIndent(map[string]any{"account": qqText, "story": story, "at": time.Now().Format(time.RFC3339), "total_before": state.TotalCoins, "total_after": after.TotalCoins, "bonus": after.Bonus, "claimed": after.Claimed, "confirmed": claimErr == nil}, "", "  ")
		if e = os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	if claimErr != nil {
		t.Fatal(claimErr)
	}
	t.Logf("verified video reward: %d -> %d (+%d), claimed=%t", state.TotalCoins, after.TotalCoins, after.Bonus, after.Claimed)
}
