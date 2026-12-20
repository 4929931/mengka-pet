package mokant

import (
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// Manual opt-in. Consume at most one existing coffee for the current work story.
func TestWorkCoffeeUseLive(t *testing.T) {
	if os.Getenv("WORK_COFFEE_LIVE_USE") != "1" {
		t.Skip("requires coffee use opt-in")
	}
	c, db, ctx, qq, qqText, petID := capturedLiveClient(t)
	flow, release, e := c.AcquirePetStateFlow(ctx, qq)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	before, e := c.GetWorkCoffee(flow, qq, petID)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("before: story=%s available=%t used=%t stock=%d", before.StoryID, before.Available, before.Used, before.Stock)
	if !before.Available {
		t.Log("no eligible coffee use; nothing consumed")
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
	r, e := w.ExecContext(flow, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) VALUES(?,'work_coffee',?,?) ON CONFLICT DO NOTHING`, binding, before.StoryID, time.Now().Format(time.RFC3339))
	if e != nil {
		t.Fatal(e)
	}
	n, _ := r.RowsAffected()
	if n == 0 {
		t.Fatal("current work coffee already processed or pending; no duplicate use")
	}
	useErr := c.UseWorkCoffee(flow, qq, petID, before)
	status := "confirmed"
	if useErr != nil {
		status = "unknown"
	}
	if _, e = w.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task='work_coffee' AND resource_id=?`, status, binding, before.StoryID); e != nil {
		t.Fatal(e)
	}
	if useErr != nil {
		t.Fatal(useErr)
	}
	after, e := c.getWorkCoffeeProcess(flow, qq, petID, before.StoryID)
	if e != nil {
		t.Fatal(e)
	}
	t.Logf("after: used=%t stock=%d available=%t", after.Used, after.Stock, after.Available)
	if !after.Used || after.Stock+1 != before.Stock {
		t.Fatal("post-use state not confirmed")
	}
	if path := os.Getenv("WORK_COFFEE_LIVE_REPORT"); path != "" {
		b, _ := json.MarshalIndent(map[string]any{"account": qqText, "at": time.Now().Format(time.RFC3339), "story": before.StoryID, "stock_before": before.Stock, "stock_after": after.Stock, "used_after": after.Used, "confirmed": true}, "", "  ")
		if e = os.WriteFile(path, b, 0600); e != nil {
			t.Fatal(e)
		}
	}
	t.Log("one coffee consumed; inventory decrement and work use flag confirmed")
}
