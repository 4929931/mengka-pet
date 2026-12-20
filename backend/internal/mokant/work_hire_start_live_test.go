package mokant

import (
	"encoding/json"
	"os"
	"sort"
	"testing"
)

// Explicit opt-in: starts one short hired work; never recalls or retries a write.
func TestHiredWorkLiveStart(t *testing.T) {
	if os.Getenv("HIRE_LIVE_START") != "1" {
		t.Skip("requires explicit live start opt-in")
	}
	c, db, ctx, qq, qqText, pet := capturedLiveClient(t)
	status, err := c.GetPetActivityStatus(ctx, qq, pet)
	snapshot, known := ReadPetActivitySnapshot(status)
	if err != nil || !known || !snapshot.Idle() {
		t.Fatalf("account not confirmed idle: %s error=%v", PetOperationResponse(status, "activity.status"), err)
	}
	// Honor every saved plan's blacklist for this account during the test.
	var planText string
	if err := db.QueryRowContext(ctx, `SELECT c.plan_json FROM pet_auto_control_configs c JOIN qq_bindings b ON b.id=c.qq_binding_id WHERE b.qq_number=?`, qqText).Scan(&planText); err != nil {
		t.Fatal(err)
	}
	var plans []struct {
		Policy string `json:"work_hire_friend_qq"`
	}
	if err := json.Unmarshal([]byte(planText), &plans); err != nil {
		t.Fatal(err)
	}
	denied := map[string]bool{qqText: true}
	for _, plan := range plans {
		var policy struct {
			Deny []string `json:"deny"`
		}
		if len(plan.Policy) > 0 && plan.Policy[0] == '{' {
			if err := json.Unmarshal([]byte(plan.Policy), &policy); err != nil {
				t.Fatal(err)
			}
			for _, q := range policy.Deny {
				denied[q] = true
			}
		}
	}
	items, err := c.ListPetHireFriends(ctx, qq)
	if err != nil {
		t.Fatal(err)
	}
	sort.SliceStable(items, func(i, j int) bool { return items[i].Bonus > items[j].Bonus })
	var target PetHireFriend
	for _, item := range items {
		if !denied[item.QQ] && item.PetID != pet && item.StateKnown && item.State == 10 && item.BonusKnown {
			target = item
			break
		}
	}
	if target.PetID == "" {
		t.Fatal("no eligible idle hire candidate")
	}
	raw, err := c.readPetOperation(ctx, qq, "activity.options", map[string]any{"pet_id": pet, "activity": "work", "career_type": int64(8), "friend_pet_id": target.PetID})
	if err != nil {
		t.Fatal(err)
	}
	var options struct {
		Options []struct {
			Name     string `json:"name"`
			SubType  int64  `json:"sub_event_type"`
			Duration int64  `json:"duration_seconds"`
			CanDo    bool   `json:"can_do"`
		} `json:"options"`
	}
	if err = json.Unmarshal(PetOperationResponse(raw, "activity.options"), &options); err != nil {
		t.Fatal(err)
	}
	option := ""
	var subtype int64
	for _, o := range options.Options {
		if o.CanDo && o.Duration > 0 && o.Duration <= 600 {
			option = o.Name
			subtype = o.SubType
			break
		}
	}
	if option == "" {
		t.Fatal("no available hired work of at most 10 minutes")
	}
	// Recheck immediately before the single mutation.
	status, err = c.GetPetActivityStatus(ctx, qq, pet)
	snapshot, known = ReadPetActivitySnapshot(status)
	if err != nil || !known || !snapshot.Idle() {
		t.Fatal("account state changed before start")
	}
	t.Logf("starting account=%s friend=%s bonus=%d%% option=%s subtype=%d", qqText, target.QQ, target.Bonus, option, subtype)
	receipt, err := c.StartPetActivity(ctx, qq, pet, "work", option, subtype, HireTarget{UIN: target.QQ, PetID: target.PetID})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("verified hire receipt=%s", PetOperationResponse(receipt, "activity.start"))
	status, err = c.GetPetActivityStatus(ctx, qq, pet)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, known = ReadPetActivitySnapshot(status)
	if !known || *snapshot.StateCode != 51 || *snapshot.Remaining <= 0 {
		t.Fatalf("active work not confirmed: %s", PetOperationResponse(status, "activity.status"))
	}
	t.Logf("active work confirmed: %s", PetOperationResponse(status, "activity.status"))
}
