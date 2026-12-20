package autocontrol

import (
	"qq-pet/backend/internal/mokant"
	"testing"
)

func TestHireFeedingStopsBeforeNodeWhenDisabledOrOffline(t *testing.T) {
	s := newWelfareFixture(t, func(action string, _ map[string]any) (any, error) {
		t.Fatalf("disabled feeding contacted node: %s", action)
		return nil, nil
	})
	target := mokant.HireTarget{UIN: "2000001", PetID: "friend-pet"}
	s.feedHiredFriend(t.Context(), 1, 10001, "own-pet", "story", target)
	if err := SaveWelfareSwitch(t.Context(), s.db, 1, hireFeedKey, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE qq_bindings SET manual_offline=1 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	s.feedHiredFriend(t.Context(), 1, 10001, "own-pet", "story", target)
	s.feedHiredFriend(t.Context(), 2, 10002, "own-pet", "story", target)
	if _, err := s.db.Exec(`UPDATE qq_bindings SET manual_offline=0 WHERE id=1`); err != nil {
		t.Fatal(err)
	}
	s.feedHiredFriend(t.Context(), 1, 10001, "own-pet", "", target)
	s.feedHiredFriend(t.Context(), 1, 10001, "own-pet", "story", mokant.HireTarget{})
}
