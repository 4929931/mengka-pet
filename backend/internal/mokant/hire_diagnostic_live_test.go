package mokant

import (
	"testing"
)

// Explicitly selected live account; reads only and never starts or recalls work.
func TestHireDiagnosticLiveReadOnly(t *testing.T) {
	c, _, ctx, qq, _, pet := capturedLiveClient(t)
	status, err := c.GetPetActivityStatus(ctx, qq, pet)
	t.Logf("status=%s error=%v", PetOperationResponse(status, "activity.status"), err)
	items, err := c.ListPetHireFriends(ctx, qq)
	if err != nil {
		t.Fatal(err)
	}
	var best PetHireFriend
	for _, item := range items {
		if item.StateKnown && item.State == 10 && item.BonusKnown && item.Bonus > best.Bonus {
			best = item
		}
	}
	if best.PetID == "" {
		t.Fatal("no idle candidate")
	}
	for _, target := range []string{"", best.PetID} {
		request := map[string]any{"pet_id": pet, "activity": "work", "career_type": int64(8)}
		if target != "" {
			request["friend_pet_id"] = target
		}
		raw, e := c.readPetOperation(ctx, qq, "activity.options", request)
		t.Logf("hired=%t bonus=%d options=%s error=%v", target != "", best.Bonus, PetOperationResponse(raw, "activity.options"), e)
	}
}
