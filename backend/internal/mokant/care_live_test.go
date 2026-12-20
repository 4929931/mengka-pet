package mokant

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

type careLiveStock struct {
	Biscuit uint64 `json:"biscuit"`
	Soap    uint64 `json:"legacy_soap"`
}

func careLiveInventory(t *testing.T, c *Client, qq int64) careLiveStock {
	t.Helper()
	food, err := c.GetPetFoodCatalog(t.Context(), qq)
	if err != nil {
		t.Fatal(err)
	}
	var f struct {
		Data struct {
			Response struct {
				Biscuit uint64 `json:"biscuit_count"`
				Known   bool   `json:"inventory_known"`
			} `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(food, &f); err != nil || !f.Data.Response.Known {
		t.Fatal("food inventory unknown", err)
	}
	bath, err := c.GetPetBathInventory(t.Context(), qq)
	if err != nil {
		t.Fatal(err)
	}
	var b struct {
		Data struct {
			Response []struct {
				ID    string `json:"item_id"`
				Count uint64 `json:"count"`
			} `json:"response"`
		} `json:"data"`
	}
	if err := json.Unmarshal(bath, &b); err != nil {
		t.Fatal(err)
	}
	stock := careLiveStock{Biscuit: f.Data.Response.Biscuit}
	found := false
	for _, item := range b.Data.Response {
		if item.ID == "1" {
			stock.Soap = item.Count
			found = true
		}
	}
	if !found {
		t.Fatal("soap inventory unknown")
	}
	return stock
}

func TestNativeCareLive(t *testing.T) {
	if os.Getenv("CARE_LIVE_READ") != "1" {
		t.Skip("requires selected account care opt-in")
	}
	c, db, ctx, qq, qqText, petID := capturedLiveClient(t)
	task := "native_care"
	friendQQ := os.Getenv("CARE_LIVE_FRIEND")
	if friendQQ != "" {
		friends, e := c.ListPetLevelFriends(ctx, qq)
		if e != nil {
			t.Fatal(e)
		}
		petID = ""
		for _, friend := range friends {
			if friend.QQ == friendQQ && friend.QQ != qqText {
				petID = friend.PetID
				break
			}
		}
		if petID == "" {
			t.Fatal("selected friend not in pet level list")
		}
		task = "native_friend_care"
	}
	before, err := c.GetNativeCareState(ctx, qq, petID)
	if err != nil {
		t.Fatal(err)
	}
	preview, err := c.GetPetCarePreview(ctx, qq, petID)
	if friendQQ != "" {
		preview, err = c.GetFriendCarePreview(ctx, qq, petID)
	}
	if err != nil {
		t.Fatal(err)
	}
	stock := careLiveInventory(t, c, qq)
	t.Logf("before hunger=%.4f cleanliness=%.4f biscuit=%d soap=%d", before.Hunger, before.Cleanliness, stock.Biscuit, stock.Soap)
	t.Logf("care dialog: %s; %s; %s", preview.Title, preview.Description, preview.Items)
	if os.Getenv("CARE_LIVE_USE") != "1" {
		return
	}
	target := float64(100)
	if friendQQ != "" {
		target = 80
	}
	if before.Hunger >= target && before.Cleanliness >= target {
		t.Log("already full; no write")
		return
	}
	if stock.Biscuit == 0 && stock.Soap == 0 {
		t.Fatal("no existing care supplies")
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
	resource := fmt.Sprintf("%s:%s:%.4f:%.4f", petID, time.Now().In(time.FixedZone("CST", 8*3600)).Format(time.DateOnly), before.Hunger, before.Cleanliness)
	r, err := w.ExecContext(ctx, `INSERT INTO pet_protocol_receipts(qq_binding_id,task,resource_id,created_at) SELECT ?,?,?,? WHERE NOT EXISTS(SELECT 1 FROM pet_protocol_receipts WHERE qq_binding_id=? AND task=? AND status IN ('running','unknown')) ON CONFLICT DO NOTHING`, binding, task, resource, time.Now().Format(time.RFC3339), binding, task)
	if err != nil {
		t.Fatal(err)
	}
	n, _ := r.RowsAffected()
	if n != 1 {
		t.Fatal("care already processed or pending; refusing repeated consumption")
	}
	careErr := c.NativeOneClickCare(ctx, qq, petID)
	after, readErr := c.GetNativeCareState(ctx, qq, petID)
	afterStock := careLiveInventory(t, c, qq)
	confirmed := careErr == nil && readErr == nil && after.Hunger >= before.Hunger && after.Cleanliness >= before.Cleanliness && (after.Hunger > before.Hunger || after.Cleanliness > before.Cleanliness)
	if friendQQ != "" {
		confirmed = confirmed && after.Hunger >= 80 && after.Cleanliness >= 80
	}
	status := "unknown"
	if confirmed {
		status = "confirmed"
	}
	if _, err = w.Exec(`UPDATE pet_protocol_receipts SET status=? WHERE qq_binding_id=? AND task=? AND resource_id=?`, status, binding, task, resource); err != nil {
		t.Fatal(err)
	}
	t.Logf("after hunger=%.4f cleanliness=%.4f biscuit=%d soap=%d; receipt=%v read=%v confirmed=%t", after.Hunger, after.Cleanliness, afterStock.Biscuit, afterStock.Soap, careErr, readErr, confirmed)
	if path := os.Getenv("CARE_LIVE_REPORT"); path != "" {
		b, _ := json.MarshalIndent(map[string]any{"account": qqText, "friend": friendQQ, "at": time.Now().Format(time.RFC3339), "before": before, "after": after, "stock_before": stock, "stock_after": afterStock, "confirmed": confirmed}, "", "  ")
		if err = os.WriteFile(path, b, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !confirmed {
		t.Fatalf("care effect not confirmed: receipt=%v read=%v", careErr, readErr)
	}
}
