package autocontrol

import (
	"fmt"
	"qq-pet/backend/internal/friendlibrary"
	"qq-pet/backend/internal/mokant"
	"qq-pet/backend/internal/timeutil"
	"testing"
	"time"
)

func TestFriendCareRequiresBothTargetVitals(t *testing.T) {
	before := mokant.NativeCareState{Hunger: 50, Cleanliness: 60}
	for _, tc := range []struct {
		after mokant.NativeCareState
		want  bool
	}{
		{mokant.NativeCareState{Hunger: 80, Cleanliness: 80}, true},
		{mokant.NativeCareState{Hunger: 80, Cleanliness: 60}, false},
		{mokant.NativeCareState{Hunger: 50, Cleanliness: 60}, false},
		{mokant.NativeCareState{Hunger: 40, Cleanliness: 80}, false},
	} {
		if friendCareVerified(before, tc.after) != tc.want {
			t.Fatalf("unexpected verification: %+v", tc)
		}
	}
}

func TestFriendCarePersistsRotationAndNeverRetriesUncertainConsumption(t *testing.T) {
	s := newWelfareFixture(t, func(action string, _ map[string]any) (any, error) {
		t.Fatalf("uncertain care must not reach node: %s", action)
		return nil, nil
	})
	var entries []friendlibrary.Entry
	for i := 0; i < 12; i++ {
		entry := interactionEntry(fmt.Sprint(2000010 + i))
		entries = append(entries, entry)
		ok, err := s.reserveProtocol(t.Context(), 1, friendCareNativeKey, entry.PetID+":lost")
		if err != nil || !ok {
			t.Fatal(err)
		}
		s.finishProtocol(t.Context(), 1, friendCareNativeKey, entry.PetID+":lost", fmt.Errorf("lost response"))
	}
	if err := publishInteractionLibrary(s.db, 1, entries); err != nil {
		t.Fatal(err)
	}
	for _, want := range []int{10, 12, 12} {
		got := s.carePetFriends(t.Context(), 1, 10001, "10001")
		if got.status != "waiting" {
			t.Fatalf("unexpected status: %+v", got)
		}
		var checked int
		if err := s.db.QueryRow(`SELECT COUNT(*) FROM pet_native_friend_care_checks WHERE retry_after>?`, timeutil.Current().Add(179*time.Minute).Unix()).Scan(&checked); err != nil || checked != want {
			t.Fatalf("rotation checked=%d want=%d err=%v", checked, want, err)
		}
	}
}

func TestFriendCareVisitsOnlyPetDirectory(t *testing.T) {
	s := newWelfareFixture(t, func(string, map[string]any) (any, error) { t.Fatal("empty directory contacted node"); return nil, nil })
	got := s.carePetFriends(t.Context(), 1, 10001, "10001")
	if got.status != "waiting" {
		t.Fatalf("empty directory: %+v", got)
	}
}
